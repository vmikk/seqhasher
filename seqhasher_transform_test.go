package main

// Tests for the sequence transformations applied before hashing
// (--canonical, --strip-gaps, --rna-to-dna), help output and the ntHash warning

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"log"
	"math/rand/v2"
	"strings"
	"testing"
)

// complementReference is an independent (map-based) IUPAC complement used as a reference in tests.
// Unlike `complement`, it maps U to A (biological complement of RNA)
var complementReference = map[byte]byte{
	'A': 'T', 'T': 'A', 'U': 'A', 'C': 'G', 'G': 'C',
	'R': 'Y', 'Y': 'R', 'K': 'M', 'M': 'K', 'B': 'V', 'V': 'B', 'D': 'H', 'H': 'D',
	'S': 'S', 'W': 'W', 'N': 'N',
	'a': 't', 't': 'a', 'u': 'a', 'c': 'g', 'g': 'c',
	'r': 'y', 'y': 'r', 'k': 'm', 'm': 'k', 'b': 'v', 'v': 'b', 'd': 'h', 'h': 'd',
	's': 's', 'w': 'w', 'n': 'n',
}

func reverseComplementReference(s []byte) []byte {
	rc := make([]byte, len(s))
	for i, c := range s {
		if cc, ok := complementReference[c]; ok {
			c = cc
		}
		rc[len(s)-1-i] = c
	}
	return rc
}

// hashPrepReference is a simple reference implementation of hashPrep.apply
func hashPrepReference(s []byte, stripGaps, rnaToDNA, canonical bool) []byte {
	out := []byte{}
	for _, c := range s {
		if stripGaps && (c == '-' || c == '.') {
			continue
		}
		if rnaToDNA || canonical {
			switch c {
			case 'U':
				c = 'T'
			case 'u':
				c = 't'
			}
		}
		out = append(out, c)
	}
	if canonical {
		if rc := reverseComplementReference(out); bytes.Compare(rc, out) < 0 {
			return rc
		}
	}
	return out
}

func TestComplementTable(t *testing.T) {
	for c := range 256 {
		if got := complement[complement[c]]; got != byte(c) {
			t.Errorf("complement is not an involution for %q: %q", byte(c), got)
		}
		want, ok := complementReference[byte(c)]
		if !ok || c == 'U' || c == 'u' {
			want = byte(c) // other characters are kept as is (U is converted to T before complementing)
		}
		if complement[c] != want {
			t.Errorf("complement[%q] = %q, want %q", byte(c), complement[c], want)
		}
	}
}

func TestNewHashPrepDisabled(t *testing.T) {
	if p := newHashPrep(config{hashTypes: []string{"sha1"}, caseSensitive: true}); p != nil {
		t.Errorf("expected nil hashPrep when no transformations are requested")
	}
}

func TestHashPrep(t *testing.T) {
	tests := []struct {
		name                           string
		stripGaps, rnaToDNA, canonical bool
		in, want                       string
	}{
		{"strip gaps", true, false, false, "AC-GT.A--C", "ACGTAC"},
		{"strip gaps, nothing to strip", true, false, false, "ACGT", "ACGT"},
		{"strip gaps, only gaps", true, false, false, "-.-", ""},
		{"strip gaps keeps U", true, false, false, "AC-GU", "ACGU"},
		{"rna to dna", false, true, false, "ACGUu-", "ACGTt-"},
		{"canonical, forward smaller", false, false, true, "AACG", "AACG"},
		{"canonical, reverse complement smaller", false, false, true, "TTGG", "CCAA"},
		{"canonical, palindrome", false, false, true, "ACGT", "ACGT"},
		{"canonical, odd palindrome-like", false, false, true, "ASA", "ASA"},
		{"canonical, IUPAC", false, false, true, "NHVMYACGTT", "AACGTRKBDN"},
		{"canonical, lowercase", false, false, true, "ttgg", "ccaa"},
		{"canonical, other characters kept", false, false, true, "X*-T", "A-*X"},
		{"canonical treats U as T", false, false, true, "UUGG", "CCAA"},
		{"canonical with gaps", true, false, true, "TT-GG", "CCAA"},
		{"canonical, empty", false, false, true, "", ""},
		{"canonical, single base", false, false, true, "T", "A"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newHashPrep(config{stripGaps: tt.stripGaps, rnaToDNA: tt.rnaToDNA, canonical: tt.canonical})
			in := []byte(tt.in)
			got := p.apply(in)
			if string(got) != tt.want {
				t.Errorf("apply(%q) = %q, want %q", tt.in, got, tt.want)
			}
			if string(in) != tt.in {
				t.Errorf("input was modified: %q, want %q", in, tt.in)
			}
			if ref := hashPrepReference([]byte(tt.in), tt.stripGaps, tt.rnaToDNA, tt.canonical); string(ref) != tt.want {
				t.Errorf("reference implementation disagrees with the test case: %q", ref)
			}
		})
	}
}

// checkHashPrep compares hashPrep with the reference implementation
// and checks strand independence of the canonical form
func checkHashPrep(t *testing.T, p *hashPrep, s []byte, stripGaps, rnaToDNA, canonical bool) {
	t.Helper()
	want := hashPrepReference(s, stripGaps, rnaToDNA, canonical)
	got := p.apply(bytes.Clone(s))
	if !bytes.Equal(got, want) {
		t.Fatalf("apply(%q) [strip=%v rna=%v canonical=%v] = %q, want %q", s, stripGaps, rnaToDNA, canonical, got, want)
	}
	if canonical {
		rc := reverseComplementReference(s)
		if gotRC := p.apply(rc); !bytes.Equal(gotRC, want) {
			t.Fatalf("canonical form differs between strands: %q -> %q, reverse complement %q -> %q", s, want, rc, gotRC)
		}
	}
}

func TestHashPrepRandom(t *testing.T) {
	const alphabet = "ACGTUNRYKMSWBDHVacgtunrykmswbdhv-.*X"
	rng := rand.New(rand.NewPCG(3, 4))
	for _, opts := range [][3]bool{{true, false, false}, {false, true, false}, {false, false, true}, {true, true, true}, {true, false, true}} {
		// The same hashPrep is reused across sequences (buffer reuse must not affect results)
		p := newHashPrep(config{stripGaps: opts[0], rnaToDNA: opts[1], canonical: opts[2]})
		for range 2000 {
			s := make([]byte, rng.IntN(40))
			for j := range s {
				// Mostly ACGT, to get long common prefixes with the reverse complement
				if rng.IntN(4) == 0 {
					s[j] = alphabet[rng.IntN(len(alphabet))]
				} else {
					s[j] = "ACGT"[rng.IntN(4)]
				}
			}
			checkHashPrep(t, p, s, opts[0], opts[1], opts[2])
		}
	}
}

// FuzzHashPrep checks hashPrep against the reference implementation
// Run with: go test -run '^$' -fuzz FuzzHashPrep -fuzztime 30s
func FuzzHashPrep(f *testing.F) {
	for _, s := range []string{"ACGT", "AC-GT.A", "ACGU", "NHVMYACGTT", "ttgg", "\xff\x00-U", ""} {
		f.Add([]byte(s), true, true, true)
		f.Add([]byte(s), false, false, true)
	}
	f.Fuzz(func(t *testing.T, s []byte, stripGaps, rnaToDNA, canonical bool) {
		p := newHashPrep(config{stripGaps: stripGaps, rnaToDNA: rnaToDNA, canonical: canonical})
		if p == nil {
			return
		}
		checkHashPrep(t, p, s, stripGaps, rnaToDNA, canonical)
	})
}

func sha1Hex(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestProcessSequencesTransforms(t *testing.T) {
	t.Run("canonical", func(t *testing.T) {
		input := ">fwd\nAACGTRKBDN\n>rc\nNHVMYACGTT\n>rna\nnhvmyacguu\n"
		got := process(t, input, config{hashTypes: []string{"sha1"}, noFileName: true, canonical: true})
		h := sha1Hex("AACGTRKBDN")
		// The output sequences are not affected (apart from the usual uppercasing)
		want := ">" + h + ";fwd\nAACGTRKBDN\n>" + h + ";rc\nNHVMYACGTT\n>" + h + ";rna\nNHVMYACGUU\n"
		if got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("canonical, case-sensitive", func(t *testing.T) {
		input := ">a\nttgg\n>b\nTTGG\n"
		got := process(t, input, config{hashTypes: []string{"sha1"}, noFileName: true, headersOnly: true, canonical: true, caseSensitive: true})
		want := sha1Hex("ccaa") + ";a\n" + sha1Hex("CCAA") + ";b\n"
		if got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("strip gaps and RNA to DNA, FASTQ", func(t *testing.T) {
		input := "@r1\nAC-GU\n+\nIIIII\n"
		got := process(t, input, config{hashTypes: []string{"sha1", "md5"}, noFileName: true, stripGaps: true, rnaToDNA: true})
		md5 := getHashFunc("md5")([]byte("ACGT"))
		want := "@" + sha1Hex("ACGT") + ";" + md5 + ";r1\nAC-GU\n+\nIIIII\n"
		if got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("all-gap sequence", func(t *testing.T) {
		var logBuf bytes.Buffer
		oldLogOutput := log.Writer()
		log.SetOutput(&logBuf)
		defer log.SetOutput(oldLogOutput)

		got := process(t, ">gaps\n---\n>b\nA-C\n", config{hashTypes: []string{"sha1"}, noFileName: true, stripGaps: true})
		want := ">;gaps\n---\n>" + sha1Hex("AC") + ";b\nA-C\n"
		if got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
		if !strings.Contains(logBuf.String(), "1 record(s) with empty sequence (after gap removal)") {
			t.Errorf("expected warning about empty sequence after gap removal, got %q", logBuf.String())
		}
	})

	t.Run("no transformations, output unchanged", func(t *testing.T) {
		input := ">a\nAC-GU\n"
		got := process(t, input, config{hashTypes: []string{"sha1"}, noFileName: true})
		if want := ">" + sha1Hex("AC-GU") + ";a\nAC-GU\n"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

func TestParseFlagsTransforms(t *testing.T) {
	setArgs(t, "seqhasher", "--canonical", "--strip-gaps", "--rna-to-dna", "in.fasta")
	cfg, err := parseFlags()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.canonical || !cfg.stripGaps || !cfg.rnaToDNA {
		t.Errorf("expected all transformation flags to be set, got %+v", cfg)
	}
}

func TestRunHelpToWriter(t *testing.T) {
	// Detailed help goes to the output writer (stdout), wherever -h is placed
	for _, args := range [][]string{
		{"seqhasher", "-h"},
		{"seqhasher", "--help"},
		{"seqhasher", "-n", "-h"},
		{"seqhasher", "in.fasta", "-h"},
		{"seqhasher", "-H", "invalid", "--help"},
	} {
		setArgs(t, args...)
		var out bytes.Buffer
		if err := run(&out); err != nil {
			t.Errorf("args %q: unexpected error: %v", args, err)
		}
		if !strings.Contains(out.String(), "Overview:") || !strings.Contains(out.String(), "--canonical") {
			t.Errorf("args %q: expected detailed help, got:\n%s", args, out.String())
		}
	}
}

func TestNthashWarning(t *testing.T) {
	for _, tt := range []struct {
		hashes string
		warn   bool
	}{
		{"sha1", false},
		{"sha1,nthash", true},
	} {
		var logBuf bytes.Buffer
		oldLogOutput := log.Writer()
		log.SetOutput(&logBuf)

		setArgs(t, "seqhasher", "-H", tt.hashes, testFastaPath)
		var out bytes.Buffer
		err := run(&out)
		log.SetOutput(oldLogOutput)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tt.hashes, err)
		}
		if got := strings.Contains(logBuf.String(), "nthash is not a reliable"); got != tt.warn {
			t.Errorf("%s: warning printed = %v, want %v (log: %q)", tt.hashes, got, tt.warn, logBuf.String())
		}
	}
}

func TestXXH128CanonicalForm(t *testing.T) {
	// XXH3-128 of the empty input, as printed by `xxhsum -H2` (pins the Hi/Lo order of the hex output)
	h := string(appendXXH128(nil, nil))
	if want := "99aa06d3014798d86001c324468d497f"; h != want {
		t.Errorf("XXH128(\"\") = %s, want %s", h, want)
	}
}
