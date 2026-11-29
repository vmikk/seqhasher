package main

// Regression tests for:
//  - whitespace in the comma-separated list of hash types
//  - options placed after positional arguments
//  - handling of empty sequences
//  - usage/help output destination and `-h` detection

import (
	"bytes"
	"flag"
	"log"
	"os"
	"reflect"
	"strings"
	"testing"
)

// setArgs replaces os.Args and the global FlagSet for the duration of a test
func setArgs(t *testing.T, args ...string) {
	t.Helper()
	oldArgs, oldCommandLine, oldUsage := os.Args, flag.CommandLine, flag.Usage
	t.Cleanup(func() {
		os.Args, flag.CommandLine, flag.Usage = oldArgs, oldCommandLine, oldUsage
	})
	os.Args = args
	flag.CommandLine = flag.NewFlagSet(args[0], flag.ContinueOnError)
}

// parseFlagsWithArgs runs parseFlags with the given command-line arguments using a fresh FlagSet
func parseFlagsWithArgs(t *testing.T, args ...string) (config, error) {
	t.Helper()
	setArgs(t, args...)
	return parseFlags()
}

func TestParseFlagsHashTypeList(t *testing.T) {
	tests := []struct {
		name      string
		hash      string
		want      []string
		errSubstr string
	}{
		{name: "Spaces after commas", hash: "sha1, md5", want: []string{"sha1", "md5"}},
		{name: "Surrounding spaces", hash: " xxh3 , rapidhash ", want: []string{"xxh3", "rapidhash"}},
		{name: "Trailing comma", hash: "sha1,", errSubstr: "Empty hash type"},
		{name: "Only spaces", hash: " ", errSubstr: "Empty hash type"},
		{name: "Invalid among valid", hash: "sha1, foo", errSubstr: "Invalid hash type: foo."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parseFlagsWithArgs(t, "seqhasher", "-hash", tt.hash, "in.fasta")
			if tt.errSubstr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errSubstr) {
					t.Fatalf("expected error containing %q, got %v", tt.errSubstr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(cfg.hashTypes, tt.want) {
				t.Errorf("hashTypes = %q, want %q", cfg.hashTypes, tt.want)
			}
		})
	}
}

func TestProcessSequencesHashListWithSpaces(t *testing.T) {
	cfg, err := parseFlagsWithArgs(t, "seqhasher", "-n", "-o", "-hash", "sha1, md5", "-")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var out bytes.Buffer
	if err := processSequences(strings.NewReader(">a\nACGT\n"), &out, cfg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// sha1 and md5 of "ACGT" (verified with sha1sum and md5sum)
	want := "2108994e17f6cca9ff2352ada92b6511db076034;f1f8f4bf413b16ad135722aa4591043e;a\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestParseFlagsPositionalArguments(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		errSubstr string
		wantIn    string
		wantOut   string
	}{
		{name: "Option after input", args: []string{"seqhasher", "in.fasta", "-n"}, errSubstr: `Unexpected option "-n"`},
		{name: "Option after output", args: []string{"seqhasher", "in.fasta", "out.fasta", "--hash", "md5"}, errSubstr: `Unexpected option "--hash"`},
		{name: "Too many arguments", args: []string{"seqhasher", "in.fasta", "out.fasta", "extra"}, errSubstr: "Too many arguments"},
		{name: "Stdin and stdout", args: []string{"seqhasher", "-n", "-", "-"}, wantIn: "-", wantOut: "-"},
		{name: "Input and output", args: []string{"seqhasher", "in.fasta", "out.fasta"}, wantIn: "in.fasta", wantOut: "out.fasta"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parseFlagsWithArgs(t, tt.args...)
			if tt.errSubstr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errSubstr) {
					t.Fatalf("expected error containing %q, got %v", tt.errSubstr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.inputFileName != tt.wantIn || cfg.outputFileName != tt.wantOut {
				t.Errorf("got input=%q output=%q, want input=%q output=%q",
					cfg.inputFileName, cfg.outputFileName, tt.wantIn, tt.wantOut)
			}
		})
	}
}

func TestProcessSequencesEmptySequence(t *testing.T) {
	var logBuf bytes.Buffer
	oldLogOutput := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(oldLogOutput)

	cfg := config{hashTypes: []string{"sha1", "md5"}, noFileName: true, headersOnly: true}
	var out bytes.Buffer
	input := ">empty1\n\n>b\nAC\n>empty2\n"
	if err := processSequences(strings.NewReader(input), &out, cfg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := ";;empty1\n" +
		"b1fb3bec6fdb22e19a94fe4c6c4481ccba2ee9f0;4144e097d2fa7a491cec2a7a4322f2bc;b\n" +
		";;empty2\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}

	logged := logBuf.String()
	if n := strings.Count(logged, "\n"); n != 1 {
		t.Errorf("expected exactly one warning line, got %d:\n%s", n, logged)
	}
	if !strings.Contains(logged, "2 record(s) with empty sequence") {
		t.Errorf("expected warning about 2 empty records, got %q", logged)
	}
}

func TestGetHashFuncEmptyAndInvalid(t *testing.T) {
	for _, ht := range supportedHashTypes {
		if got := getHashFunc(ht)(nil); got != "" {
			t.Errorf("%s: expected empty hash for empty input, got %q", ht, got)
		}
	}

	defer func() {
		if recover() == nil {
			t.Errorf("expected panic for unsupported hash type")
		}
	}()
	getHashFunc("sha256")
}

func TestPrintUsageOutputAndHelpDetection(t *testing.T) {
	// Short usage: flag defaults must be written to the provided writer, not to stderr
	setArgs(t, "seqhasher")
	flag.Bool("headersonly", false, "Output only headers")
	var short bytes.Buffer
	printUsage(&short)
	if !strings.Contains(short.String(), "-headersonly") {
		t.Errorf("expected flag defaults in usage output, got:\n%s", short.String())
	}

	// Detailed help must be shown when -h is not the first argument
	for _, args := range [][]string{
		{"seqhasher", "-n", "-h"},
		{"seqhasher", "--hash", "md5", "--help"},
		{"seqhasher", "-help"},
	} {
		os.Args = args
		var buf bytes.Buffer
		printUsage(&buf)
		if !strings.Contains(buf.String(), "Overview:") {
			t.Errorf("args %q: expected detailed help, got:\n%s", args, buf.String())
		}
	}
}
