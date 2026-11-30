// This file is part of SeqHasher program (by Vladimir Mikryukov)
// and is licensed under GNU GPL-3.0-or-later.
// See the LICENSE file in the root of the source tree
// or <http://www.gnu.org/licenses/gpl-3.0.html>.

package main

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha3"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"github.com/shenwei356/bio/seq"
	"github.com/shenwei356/bio/seqio/fastx"

	"github.com/cespare/xxhash/v2"
	"github.com/go-faster/city"
	"github.com/spaolacci/murmur3"
	"github.com/vkudryk/rapidhash-go"
	"github.com/zeebo/blake3"
	"github.com/zeebo/xxh3"

	"github.com/cloudflare/circl/xof/k12"
	"github.com/fatih/color"
	"github.com/will-rowe/nthash"
)

// Version of the program
// (may be overridden at build time with `-ldflags "-X main.version=x.y.z"`)
var version = "1.3.0"

const defaultHashType = "sha1" // Default hash type

var supportedHashTypes = []string{"sha1", "sha3", "md5", "xxhash", "xxh3", "cityhash", "murmur3", "nthash", "blake3", "k12", "rapidhash", "rapidhash32"}

// Configuration structure (flags)
type config struct {
	headersOnly    bool
	hashTypes      []string
	noFileName     bool
	caseSensitive  bool
	inputFileName  string
	outputFileName string
	nameOverride   string
	showVersion    bool
}

func main() {
	if err := run(os.Stdout); err != nil {
		log.Fatalf("%v", err)
	}
}

func run(w io.Writer) error {

	cfg, err := parseFlags()
	if err != nil {
		return err
	}

	if cfg.showVersion {
		fmt.Fprintf(w, "SeqHasher %s\n", version)
		return nil
	}

	if cfg.inputFileName == "" {
		printUsage(w)
		return nil
	}

	input, err := getInput(cfg.inputFileName)
	if err != nil {
		return fmt.Errorf("error opening input: %w", err)
	}
	defer input.Close()

	output := w
	if cfg.outputFileName != "" && cfg.outputFileName != "-" {
		outputFile, err := getOutput(cfg.outputFileName)
		if err != nil {
			return fmt.Errorf("error opening output: %w", err)
		}
		defer outputFile.Close()
		output = outputFile
	}

	return processSequences(input, output, cfg)
}

func parseFlags() (config, error) {
	cfg := config{}

	flag.BoolVar(&cfg.headersOnly, "headersonly", false, "Output only headers")
	flag.BoolVar(&cfg.headersOnly, "o", false, "Output only headers (shorthand)")

	var hashTypesString string
	flag.StringVar(&hashTypesString, "hash", defaultHashType, "Hash type(s) (comma-separated: sha1, sha3, md5, xxhash, xxh3, cityhash, murmur3, nthash, blake3, k12, rapidhash, rapidhash32)")
	flag.StringVar(&hashTypesString, "H", defaultHashType, "Hash type(s) (shorthand)")

	flag.BoolVar(&cfg.noFileName, "nofilename", false, "Do not include file name in output")
	flag.BoolVar(&cfg.noFileName, "n", false, "Do not include file name in output (shorthand)")

	flag.BoolVar(&cfg.caseSensitive, "casesensitive", false, "Case-sensitive hashing")
	flag.BoolVar(&cfg.caseSensitive, "c", false, "Case-sensitive hashing (shorthand)")

	flag.StringVar(&cfg.nameOverride, "name", "", "Override input file name in output")
	flag.StringVar(&cfg.nameOverride, "f", "", "Override input file name in output (shorthand)")

	flag.BoolVar(&cfg.showVersion, "version", false, "Show version information")
	flag.BoolVar(&cfg.showVersion, "v", false, "Show version information (shorthand)")

	flag.Usage = func() {
		printUsage(os.Stderr)
	}
	flag.Parse()

	// Go's flag package stops parsing at the first positional argument,
	// so any option placed after the file names would otherwise be
	// silently treated as a file name (e.g., `seqhasher in.fa -n` would write to a file named "-n")
	for _, arg := range flag.Args() {
		if strings.HasPrefix(arg, "-") && arg != "-" {
			return config{}, fmt.Errorf("unexpected option %q after file name(s): options must be placed before <input_file> and [output_file]", arg)
		}
	}
	if flag.NArg() > 2 {
		return config{}, fmt.Errorf("too many arguments (%d): expected <input_file> and optional [output_file]", flag.NArg())
	}

	cfg.inputFileName = flag.Arg(0)
	cfg.outputFileName = flag.Arg(1)

	// Parse hash types (store trimmed names, so that e.g. "sha1, md5" works as expected)
	for _, ht := range strings.Split(hashTypesString, ",") {
		ht = strings.TrimSpace(ht)
		if ht == "" {
			return config{}, fmt.Errorf("empty hash type in list %q. Supported types are: %s", hashTypesString, strings.Join(supportedHashTypes, ", "))
		}
		if !isValidHashType(ht) {
			return config{}, fmt.Errorf("invalid hash type: %s. Supported types are: %s", ht, strings.Join(supportedHashTypes, ", "))
		}
		cfg.hashTypes = append(cfg.hashTypes, ht)
	}

	return cfg, nil
}

func isValidHashType(hashType string) bool {
	for _, supported := range supportedHashTypes {
		if hashType == supported {
			return true
		}
	}
	return false
}

func getInput(fileName string) (io.ReadCloser, error) {
	if fileName == "" || fileName == "-" {
		return os.Stdin, nil
	}
	return os.Open(fileName)
}

func getOutput(fileName string) (io.WriteCloser, error) {
	if fileName == "" || fileName == "-" {
		return os.Stdout, nil
	}
	return os.Create(fileName)
}

// isHelpRequested reports whether -h, -help or --help is present among the command-line arguments
func isHelpRequested() bool {
	for _, arg := range os.Args[1:] {
		if arg == "--" {
			break
		}
		if arg == "-h" || arg == "-help" || arg == "--help" {
			return true
		}
	}
	return false
}

func printUsage(w io.Writer) {
	if isHelpRequested() {
		fmt.Fprintf(w, "\n%s%s%s\n",
			color.HiGreenString("SeqHasher"),
			color.WhiteString(" : "),
			color.HiMagentaString("DNA Sequence Hashing Tool"))
		fmt.Fprintf(w, "%s  %s\n", color.HiCyanString("version:"), color.WhiteString(version))
		fmt.Fprintln(w, color.WhiteString("====================================="))
		fmt.Fprintln(w, color.HiCyanString("Usage:"))
		fmt.Fprintf(w, "  %s\n", color.WhiteString("seqhasher [options] <input_file> [output_file]"))
		fmt.Fprintln(w, color.HiCyanString("\nOverview:"))
		fmt.Fprintln(w, color.WhiteString("  SeqHasher takes DNA sequences from a FASTA/FASTQ file, computes a hash digest for each sequence,"))
		fmt.Fprintln(w, color.WhiteString("  and generates an output file with modified headers."))
		fmt.Fprintln(w, color.WhiteString("  For input/output via stdin/stdout, use '-' instead of the file name."))
		fmt.Fprintln(w, color.WhiteString("  Options must be placed before the file names."))
		fmt.Fprintln(w, color.HiCyanString("\nOptions:"))
		fmt.Fprintf(w, "  %s, %s %s\n", color.HiMagentaString("-o"), color.HiMagentaString("--headersonly"), color.WhiteString("  Output only sequence headers, excluding the sequences themselves"))
		fmt.Fprintf(w, "  %s, %s %s\n", color.HiMagentaString("-H"), color.HiMagentaString("--hash <type1,type2,...>"), color.WhiteString("Hash algorithm(s): sha1 (default), sha3, md5, xxhash, xxh3, cityhash, murmur3, nthash, blake3, k12, rapidhash, rapidhash32"))
		fmt.Fprintf(w, "  %s, %s %s\n", color.HiMagentaString("-c"), color.HiMagentaString("--casesensitive"), color.WhiteString("Take into account sequence case. By default, sequences are converted to uppercase"))
		fmt.Fprintf(w, "  %s, %s %s\n", color.HiMagentaString("-n"), color.HiMagentaString("--nofilename"), color.WhiteString("   Omit the file name from the sequence header"))
		fmt.Fprintf(w, "  %s, %s %s\n", color.HiMagentaString("-f"), color.HiMagentaString("--name <text>"), color.WhiteString("  Replace the input file's name in the header with <text>"))
		fmt.Fprintf(w, "  %s, %s %s\n", color.HiMagentaString("-v"), color.HiMagentaString("--version"), color.WhiteString("      Print the version of the program and exit"))
		fmt.Fprintf(w, "  %s, %s %s\n", color.HiMagentaString("-h"), color.HiMagentaString("--help"), color.WhiteString("         Show this help message and exit"))
		fmt.Fprintln(w, color.HiCyanString("\nArguments:"))
		fmt.Fprintf(w, "  %s %s\n", color.HiMagentaString("<input_file>"), color.WhiteString("    Path to the input FASTA/FASTQ file (supports gzip, zstd, xz, or bzip2 compression)"))
		fmt.Fprintf(w, "  %s\n", color.WhiteString("                 or '-' for standard input (stdin)"))
		fmt.Fprintf(w, "  %s %s\n", color.HiMagentaString("[output_file]"), color.WhiteString("   Path to the output file or '-' for standard output (stdout)"))
		fmt.Fprintln(w, color.WhiteString("                   If omitted, output is sent to stdout."))
		fmt.Fprintln(w, color.HiCyanString("\nExamples:"))
		fmt.Fprintln(w, color.WhiteString("  seqhasher input.fasta.gz output.fasta"))
		fmt.Fprintln(w, color.WhiteString("  cat input.fasta | seqhasher --name 'Sample' --hash xxhash - - > output.fasta"))
		fmt.Fprintln(w, color.WhiteString("  seqhasher --headersonly --nofilename --hash sha1,nthash input.fa.gz - > headers.txt"))
		fmt.Fprintln(w, color.WhiteString("\nFor more information, visit the GitHub repository:"))
		fmt.Fprintln(w, color.WhiteString("https://github.com/vmikk/seqhasher"))
	} else {
		fmt.Fprintf(w, "SeqHasher v%s\n", version)
		fmt.Fprintf(w, "Usage: %s [options] <input_file> [output_file]\n", os.Args[0])
		fmt.Fprintf(w, "Options:\n")
		// flag.PrintDefaults writes to the FlagSet output (stderr by default), redirect it to w
		prevOutput := flag.CommandLine.Output()
		flag.CommandLine.SetOutput(w)
		flag.PrintDefaults()
		flag.CommandLine.SetOutput(prevOutput)
		fmt.Fprintf(w, "\nSupported hash types: %s\n", strings.Join(supportedHashTypes, ", "))
		fmt.Fprintf(w, "If input_file is '-' or omitted, reads from stdin.\n")
		fmt.Fprintf(w, "If output_file is '-' or omitted, writes to stdout.\n")
		fmt.Fprintf(w, "Options must be placed before file names.\n")
		fmt.Fprintf(w, "\nFor more detailed help, use -h or --help.\n")
	}
}

func processSequences(input io.Reader, output io.Writer, cfg config) error {
	writer := bufio.NewWriter(output)
	defer writer.Flush()

	inputFileName := cfg.inputFileName
	if cfg.nameOverride != "" {
		inputFileName = cfg.nameOverride
	} else if inputFileName == "-" {
		cfg.noFileName = true // Skip filename for stdin unless overridden
	}

	// Disable sequence validation (any characters are allowed in sequences)
	seq.ValidateSeq = false

	reader, err := fastx.NewReaderFromIO(seq.DNA, bufio.NewReader(input), fastx.DefaultIDRegexp)
	if err != nil {
		return fmt.Errorf("failed to create reader: %w", err)
	}
	defer reader.Close()

	var emptyRecords int // number of records with empty sequences

	for {
		record, err := reader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("error reading record: %w", err)
		}
		// fastx pools records; FASTA reads can inherit quality from a prior FASTQ read
		if !reader.IsFastq {
			record.Seq.Qual = nil
			record.Seq.QualValue = nil
		}

		seq := record.Seq.Seq

		// Strip all whitespace characters from sequence before processing
		// (as defined by Unicode's White Space property, which includes
		// '\t', '\n', '\v', '\f', '\r', ' ', U+0085 (NEL), U+00A0 (NBSP)
		seq = bytes.Join(bytes.Fields(seq), nil)

		// Convert sequence to uppercase if case-insensitive hashing is enabled
		if !cfg.caseSensitive {
			seq = bytes.ToUpper(seq)
		}
		record.Seq.Seq = seq // Update the sequence in-place

		// Compute hashes (empty sequences get empty hash fields)
		hashes := make([]string, 0, len(cfg.hashTypes))
		if len(seq) == 0 {
			emptyRecords++
		}
		for _, hashType := range cfg.hashTypes {
			hashFunc := getHashFunc(hashType)
			hashes = append(hashes, hashFunc(seq))
		}

		// Modify header in-place
		if cfg.noFileName {
			if len(hashes) > 0 {
				record.Name = []byte(fmt.Sprintf("%s;%s", strings.Join(hashes, ";"), record.Name))
			}
		} else {
			if len(hashes) > 0 {
				record.Name = []byte(fmt.Sprintf("%s;%s;%s", inputFileName, strings.Join(hashes, ";"), record.Name))
			} else {
				record.Name = []byte(fmt.Sprintf("%s;%s", inputFileName, record.Name))
			}
		}

		if cfg.headersOnly {
			if _, err := fmt.Fprintf(writer, "%s\n", record.Name); err != nil {
				return fmt.Errorf("error writing header: %w", err)
			}
		} else {
			if _, err := writer.Write(record.Format(0)); err != nil {
				return fmt.Errorf("error writing record: %w", err)
			}
		}
	}

	if emptyRecords > 0 {
		log.Printf("Warning: %d record(s) with empty sequence found; their hash fields are left empty", emptyRecords)
	}

	return writer.Flush()
}

// normalizeSeq removes all whitespace characters from the sequence
// and optionally converts it to uppercase.
// ASCII sequences (the common case) are processed in place without allocations, 8 bytes at a time.
// Sequences containing non-ASCII bytes are processed with Unicode-aware functions
// (whitespace as defined by Unicode's White Space property, including U+0085 (NEL) and U+00A0 (NBSP)).
// The result is identical to `bytes.ToUpper(bytes.Join(bytes.Fields(s), nil))` (without ToUpper if !toUpper).
func normalizeSeq(s []byte, toUpper bool) []byte {
	var lowBytes uint64 // non-zero if there are bytes < 0x21 (control characters or space)

	i := 0
	for ; i+8 <= len(s); i += 8 {
		w := binary.LittleEndian.Uint64(s[i:])
		if w&swarHigh != 0 {
			// Non-ASCII bytes found.
			// NB. the preceding bytes may already be converted to uppercase,
			// which does not affect the result of the Unicode-aware processing
			return normalizeSeqUnicode(s, toUpper)
		}
		// For ASCII bytes b (< 0x80), adding a constant < 0x80 to each byte never carries over,
		// so the high bit of each byte in the sum indicates whether b >= (0x80 - constant)
		lowBytes |= ^(w + swarOnes*(0x80-0x21)) & swarHigh // b < 0x21
		if toUpper {
			geA := w + swarOnes*(0x80-'a')      // b >= 'a'
			gtZ := w + swarOnes*(0x80-'z'-1)    // b > 'z'
			w ^= ((geA &^ gtZ) & swarHigh) >> 2 // clear the 0x20 bit of lowercase letters
			binary.LittleEndian.PutUint64(s[i:], w)
		}
	}
	for ; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			return normalizeSeqUnicode(s, toUpper)
		}
		if c < 0x21 {
			lowBytes = 1
		}
		if toUpper && 'a' <= c && c <= 'z' {
			s[i] = c - ('a' - 'A')
		}
	}

	if lowBytes == 0 {
		return s // common case: no whitespace
	}

	// Remove whitespace (in place)
	n := 0
	for _, c := range s {
		if asciiSpace[c] == 0 {
			s[n] = c
			n++
		}
	}
	return s[:n]
}

// normalizeSeqUnicode is the Unicode-aware (allocating) version of normalizeSeq
func normalizeSeqUnicode(s []byte, toUpper bool) []byte {
	s = bytes.Join(bytes.Fields(s), nil)
	if toUpper {
		s = bytes.ToUpper(s)
	}
	return s
}


// getHashFunc returns a function that takes a byte slice and returns a hex string
// of the hash based on the specified hash type.
// For empty input, the returned function returns an empty string.
// The hash type must be one of `supportedHashTypes` (validated in `parseFlags`).
func getHashFunc(hashType string) func([]byte) string {
	if !isValidHashType(hashType) {
		panic(fmt.Sprintf("getHashFunc: unsupported hash type %q", hashType))
	}
	return func(data []byte) string {
		if len(data) == 0 {
			return ""
		}

		switch hashType {

		case "sha1":
			hash := sha1.Sum(data)
			return hex.EncodeToString(hash[:])
		case "sha3":
			hash := sha3.Sum512(data)
			return hex.EncodeToString(hash[:])
		case "md5":
			hash := md5.Sum(data)
			return hex.EncodeToString(hash[:])
		case "xxhash":
			hash := xxhash.Sum64(data)
			return fmt.Sprintf("%016x", hash)
		case "xxh3":
			hash := xxh3.Hash(data)
			return fmt.Sprintf("%016x", hash)
		case "cityhash":
			hash := city.Hash128(data)
			return fmt.Sprintf("%016x%016x", hash.High, hash.Low)
		case "murmur3":
			h1, h2 := murmur3.Sum128(data)
			return fmt.Sprintf("%016x%016x", h1, h2)
		case "nthash":
			hasher, err := nthash.NewHasher(&data, uint(len(data)))
			if err != nil {
				log.Printf("Error creating ntHash hasher: %v", err)
				return ""
			}
			hash, _ := hasher.Next(false) // false for non-canonical hash
			return fmt.Sprintf("%016x", hash)
		case "blake3":
			hash := blake3.Sum256(data)
			return hex.EncodeToString(hash[:])
		case "k12":
			x := k12.NewDraft10(nil)
			_, _ = x.Write(data)
			out := make([]byte, 128) // 128 bytes = 1024 bits
			_, _ = x.Read(out)
			return hex.EncodeToString(out)
		case "rapidhash":
			hash := rapidhash.Hash(data)
			return fmt.Sprintf("%016x", hash)
		case "rapidhash32":
			h64 := rapidhash.Hash(data)
			h32 := uint32(h64) ^ uint32(h64>>32) // Fold to 32-bit
			return fmt.Sprintf("%08x", h32)
		default: // Unreachable (hash type is validated above)
			panic(fmt.Sprintf("getHashFunc: unsupported hash type %q", hashType))
		}
	}
}
