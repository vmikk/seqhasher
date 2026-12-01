package main

// Benchmarks for sequence processing
// Run with: go test -run '^$' -bench . -benchmem

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"testing"
)

// makeFASTX generates n random records with sequences of the given length
// (deterministic; lowercase letters are included to exercise case conversion)
func makeFASTX(n, length int, fastq bool) []byte {
	const alphabet = "ACGTACGTACGTacgtN"
	rng := rand.New(rand.NewPCG(1, 2))
	var buf bytes.Buffer
	s := make([]byte, length)
	q := bytes.Repeat([]byte{'I'}, length)
	for i := range n {
		for j := range s {
			s[j] = alphabet[rng.IntN(len(alphabet))]
		}
		if fastq {
			fmt.Fprintf(&buf, "@read%d sample=S1\n%s\n+\n%s\n", i, s, q)
		} else {
			fmt.Fprintf(&buf, ">seq%d;size=%d\n%s\n", i, rng.IntN(1000)+1, s)
		}
	}
	return buf.Bytes()
}

func benchmarkProcess(b *testing.B, data []byte, cfg config) {
	b.Helper()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if err := processSequences(bytes.NewReader(data), io.Discard, cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkProcessSequences(b *testing.B) {
	fasta := makeFASTX(20000, 250, false) // e.g., amplicons
	fastq := makeFASTX(20000, 150, true)  // e.g., short reads

	for _, hashes := range []string{"sha1", "xxhash", "xxh3", "sha3", "k12", "sha1,md5,xxhash"} {
		cfg := config{hashTypes: strings.Split(hashes, ","), inputFileName: "sample.fasta"}
		b.Run("fasta/"+hashes, func(b *testing.B) { benchmarkProcess(b, fasta, cfg) })
	}

	// Sequence transformations before hashing (compare with "fasta/xxh3")
	b.Run("fasta/xxh3+canonical", func(b *testing.B) {
		benchmarkProcess(b, fasta, config{hashTypes: []string{"xxh3"}, inputFileName: "sample.fasta", canonical: true})
	})
	b.Run("fasta/xxh3+strip-gaps+rna-to-dna", func(b *testing.B) {
		benchmarkProcess(b, fasta, config{hashTypes: []string{"xxh3"}, inputFileName: "sample.fasta", stripGaps: true, rnaToDNA: true})
	})

	b.Run("fasta-headers/sha1", func(b *testing.B) {
		benchmarkProcess(b, fasta, config{hashTypes: []string{"sha1"}, headersOnly: true, noFileName: true})
	})
	b.Run("fastq/sha1", func(b *testing.B) {
		benchmarkProcess(b, fastq, config{hashTypes: []string{"sha1"}, inputFileName: "sample.fastq"})
	})
}

// normalizeSeqReference is the original (allocating) implementation of normalizeSeq
func normalizeSeqReference(s []byte, toUpper bool) []byte {
	s = bytes.Join(bytes.Fields(s), nil)
	if toUpper {
		s = bytes.ToUpper(s)
	}
	return s
}

func TestNormalizeSeq(t *testing.T) {
	tests := []struct {
		in, want string
		toUpper  bool
	}{
		{"acgtN", "ACGTN", true},
		{"acgtN", "acgtN", false},
		{" A C\tG\r\nT\v\f ", "ACGT", true},
		{"", "", true},
		{" \t\r\n", "", true},
		{"ac-gt.n*", "AC-GT.N*", true},
		{"ac\u00a0gt\u0085n", "ACGTN", true}, // Unicode whitespace (NBSP, NEL)
		{"acg\u00e9", "ACG\u00c9", true},     // non-ASCII letter
		{"acg\u00e9 t", "acg\u00e9t", false},
		// longer than 8 bytes (word-at-a-time processing)
		{"acgtacgtACGTnnnnacgtac", "ACGTACGTACGTNNNNACGTAC", true},
		{"acgtacgt acgtacgt\tacgt\x00\x1fZ", "ACGTACGTACGTACGTACGT\x00\x1fZ", true},
		{"acgtacgtacgtacgt\u00a0acgt", "ACGTACGTACGTACGTACGT", true},
		{"acgtacgtacgtacgt\u00e9acgt", "acgtacgtacgtacgt\u00e9acgt", false},
		{"@[`{~acgtacgtAZaz", "@[`{~ACGTACGTAZAZ", true}, // characters around letter ranges // non-ASCII, case-sensitive
	}
	for _, tt := range tests {
		if got := normalizeSeq([]byte(tt.in), tt.toUpper); string(got) != tt.want {
			t.Errorf("normalizeSeq(%q, %v) = %q, want %q", tt.in, tt.toUpper, got, tt.want)
		}
	}
}

// FuzzNormalizeSeq checks that the optimized normalizeSeq is equivalent to the original implementation
// Run with: go test -run '^$' -fuzz FuzzNormalizeSeq -fuzztime 30s
func FuzzNormalizeSeq(f *testing.F) {
	for _, s := range []string{"ACGT", "ac gt\t\r\n", "ac\u00a0gt\u0085", "acg\u00e9", "\xff\xfe", "", "acgtacgtacgt\u00a0acgt", "acgtacgt  acgtacgtNNNN\t", "\x7f\x80acgtacgtacgt"} {
		f.Add([]byte(s), true)
		f.Add([]byte(s), false)
	}
	f.Fuzz(func(t *testing.T, s []byte, toUpper bool) {
		want := normalizeSeqReference(bytes.Clone(s), toUpper)
		got := normalizeSeq(bytes.Clone(s), toUpper)
		if !bytes.Equal(got, want) {
			t.Errorf("normalizeSeq(%q, %v) = %q, want %q", s, toUpper, got, want)
		}
	})
}

func BenchmarkNormalizeSeq(b *testing.B) {
	// 250 bp random sequence (last line of a generated FASTA record)
	rec := bytes.Split(bytes.TrimSpace(makeFASTX(1, 250, false)), []byte("\n"))
	data := rec[len(rec)-1]
	buf := make([]byte, len(data))
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		copy(buf, data)
		normalizeSeq(buf, true)
	}
}
