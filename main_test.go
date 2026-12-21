package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestParseArgs(t *testing.T) {
	makeFlags := func() (*flag.FlagSet, *bool) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		f := fs.Bool("keep-all", false, "")
		return fs, f
	}

	cases := []struct {
		name     string
		args     []string
		wantIn   string
		wantOut  string
		wantFlag bool
		wantErr  bool
	}{
		{"flag before", []string{"-keep-all", "a.epub", "out"}, "a.epub", "out", true, false},
		{"flag between", []string{"a.epub", "-keep-all", "out"}, "a.epub", "out", true, false},
		{"flag after", []string{"a.epub", "-keep-all"}, "a.epub", "", true, false},
		{"double dash two paths", []string{"--", "-in.epub", "-out"}, "-in.epub", "-out", false, false},
		{"bool flag then double dash", []string{"-keep-all", "--", "-in.epub", "-out"}, "-in.epub", "-out", true, false},
		{"no paths", []string{"-keep-all"}, "", "", true, true},
		{"too many paths", []string{"a", "b", "c"}, "", "", false, true},
		{"unknown flag", []string{"-nope", "a.epub"}, "", "", false, true},
	}

	for _, tc := range cases {
		fs, keepAll := makeFlags()
		in, out, err := parseArgs(fs, tc.args)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, wantErr = %v", tc.name, err, tc.wantErr)
			continue
		}
		if err != nil {
			if !errors.Is(err, errUsage) {
				t.Errorf("%s: error should wrap errUsage, got %v", tc.name, err)
			}
			continue
		}
		if in != tc.wantIn || out != tc.wantOut || *keepAll != tc.wantFlag {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q, %v)", tc.name, in, out, *keepAll, tc.wantIn, tc.wantOut, tc.wantFlag)
		}
	}

	// Subcommand -h/--help must return flag.ErrHelp rather than errUsage.
	fs, _ := makeFlags()
	if _, _, err := parseArgs(fs, []string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("parseArgs(-h) err = %v, want flag.ErrHelp", err)
	}
}

func TestParseClassMap(t *testing.T) {
	m, err := parseClassMap("ep=epigraph,pt=h1,,dropme=drop")
	if err != nil {
		t.Fatal(err)
	}
	if m["ep"] != "epigraph" || m["pt"] != "h1" || m["dropme"] != "drop" || len(m) != 3 {
		t.Errorf("unexpected map: %v", m)
	}
	for _, bad := range []string{"noequals", "cls=unknown"} {
		if _, err := parseClassMap(bad); !errors.Is(err, errUsage) {
			t.Errorf("parseClassMap(%q) err = %v, want errUsage", bad, err)
		}
	}
}

func TestRunCLI(t *testing.T) {
	if err := run(nil); !errors.Is(err, errUsage) {
		t.Errorf("empty args should return errUsage, got %v", err)
	}
	if err := run([]string{"unknown"}); !errors.Is(err, errUsage) {
		t.Errorf("unknown command should return errUsage, got %v", err)
	}
	if err := run([]string{"help"}); err != nil {
		t.Errorf("help failed: %v", err)
	}
	for _, sub := range [][]string{{"unpack", "-h"}, {"unpack", "--help"}, {"pack", "-h"}, {"pack", "--help"}} {
		if err := run(sub); err != nil {
			t.Errorf("%v failed: %v", sub, err)
		}
	}
	if err := run([]string{"version"}); err != nil {
		t.Errorf("version failed: %v", err)
	}
	if err := run([]string{"-version"}); err != nil {
		t.Errorf("-version failed: %v", err)
	}
	if err := run([]string{"pack", "-jpeg-quality", "99", "dir"}); !errors.Is(err, errUsage) {
		t.Errorf("out-of-range -jpeg-quality should return errUsage, got %v", err)
	}

	// Extensionless unpack input defaults to "<input>_md", and uppercase ".ZIP" pack defaults to "<stem>.clean.epub".
	dir := t.TempDir()
	noExtEPUB := filepath.Join(dir, "mybook")
	writeTestZip(t, noExtEPUB, messyBookFiles(""))
	if err := run([]string{"unpack", noExtEPUB}); err != nil {
		t.Fatalf("unpack extensionless failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mybook_md", "book.md")); err != nil {
		t.Errorf("expected default output dir mybook_md/book.md: %v", err)
	}

	upperZip := filepath.Join(dir, "BOOK.ZIP")
	writeTestZip(t, upperZip, map[string]string{
		"book.md": "---\ntitle: Zip Book\nlanguage: en\n---\n\n## One\n\nHello.\n",
	})
	if err := run([]string{"pack", upperZip}); err != nil {
		t.Fatalf("pack .ZIP failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "BOOK.clean.epub")); err != nil {
		t.Errorf("expected BOOK.clean.epub (case-insensitive .ZIP trim): %v", err)
	}
}
