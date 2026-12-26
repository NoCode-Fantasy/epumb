package main

import (
	"encoding/json"
	"epubmd/internal/pack"
	"epubmd/internal/unpack"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
)

// ============================================================================
// CLI Entrypoint & Argument Parsing
// ============================================================================

var version = "dev"

func init() {
	version = resolveVersion(version)
}

func resolveVersion(base string) string {
	if base != "" && base != "dev" {
		return base
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	var rev, modified string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			modified = s.Value
		}
	}
	if rev == "" {
		return "dev"
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if modified == "true" {
		return "dev-" + rev + "-dirty"
	}
	return "dev-" + rev
}

const usage = `usage:
  epubmd unpack [options] book.epub [output_dir]
  epubmd pack   [options] dir|archive.zip [output.epub]
  epubmd version

unpack options:
  -map class=action,...  break, quote, epigraph, center, right, plain, h1, h2, h3, drop
  -keep-all              keep pages normally filtered out as non-book matter
  -no-small-images       skip small decorative images
  -fonts                 extract embedded fonts into fonts/ directory
  -j                     write summary as JSON to stdout

pack options:
  -jpeg-quality N        recompress JPEGs at quality N (1-95, lossy; default: untouched)
  -j                     write summary as JSON to stdout
`

var errUsage = errors.New("invalid usage")

func main() {
	err := run(os.Args[1:], os.Stdout)
	switch {
	case errors.Is(err, errUsage):
		fmt.Fprintf(os.Stderr, "%v\n\n%s", err, usage)
		os.Exit(2)
	case err != nil:
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// isBoolFlagToken reports whether tok takes no following flag value token.
func isBoolFlagToken(flags *flag.FlagSet, tok string) bool {
	if tok == "--" || !strings.HasPrefix(tok, "-") || strings.Contains(tok, "=") {
		return true
	}
	name := strings.TrimLeft(tok, "-")
	f := flags.Lookup(name)
	if f == nil {
		return true
	}
	bf, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && bf.IsBoolFlag()
}

// parseArgs extracts flags along with 1 or 2 positional paths (input and optional output).
// Go's standard flag package stops parsing at the first non-flag argument, so we collect
// positional paths as we encounter them and continue parsing the remaining flags.
func parseArgs(flags *flag.FlagSet, args []string) (inputPath, outputPath string, err error) {
	var paths []string

	for len(args) > 0 {
		if args[0] == "--" {
			paths = append(paths, args[1:]...)
			break
		}
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return "", "", flag.ErrHelp
			}
			return "", "", fmt.Errorf("%w: %v", errUsage, err)
		}
		remaining := flags.Args()
		consumed := len(args) - len(remaining)
		if consumed > 0 && args[consumed-1] == "--" && (consumed < 2 || isBoolFlagToken(flags, args[consumed-2])) {
			paths = append(paths, remaining...)
			break
		}
		if len(remaining) > 0 {
			paths, args = append(paths, remaining[0]), remaining[1:]
		} else {
			break
		}
	}

	if len(paths) < 1 || len(paths) > 2 {
		return "", "", errUsage
	}
	if len(paths) == 2 {
		return paths[0], paths[1], nil
	}
	return paths[0], "", nil
}

// ============================================================================
// Subcommand Dispatch
// ============================================================================

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}

	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	switch command {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return nil

	case "version", "-version", "--version":
		fmt.Fprintln(stdout, "epubmd", version)
		return nil

	case "unpack":
		err := runUnpack(flags, args[1:], stdout)
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return nil
		}
		return err

	case "pack":
		err := runPack(flags, args[1:], stdout)
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return nil
		}
		return err
	}

	return fmt.Errorf("%w: unknown command %q", errUsage, command)
}

// parseClassMap parses comma-separated "class=action" pairs for unpack -map.
func parseClassMap(raw string) (map[string]string, error) {
	result := map[string]string{}
	for pair := range strings.SplitSeq(raw, ",") {
		if pair == "" {
			continue
		}
		className, action, found := strings.Cut(pair, "=")
		if !found || className == "" || !unpack.ValidActions[action] {
			return nil, fmt.Errorf("%w: invalid -map entry %q", errUsage, pair)
		}
		result[className] = action
	}
	return result, nil
}

// runUnpack executes the "unpack" subcommand with default output dir derivation.
func runUnpack(flags *flag.FlagSet, args []string, stdout io.Writer) error {
	options := unpack.Options{Version: version}

	classMapFlag := flags.String("map", "", "")
	flags.BoolVar(&options.KeepAll, "keep-all", false, "")
	flags.BoolVar(&options.NoSmall, "no-small-images", false, "")
	flags.BoolVar(&options.Fonts, "fonts", false, "")
	jsonOut := flags.Bool("j", false, "")

	inputPath, outputDir, err := parseArgs(flags, args)
	if err != nil {
		return err
	}

	options.Map, err = parseClassMap(*classMapFlag)
	if err != nil {
		return err
	}

	// Default output directory: "book.epub" -> "book".
	if outputDir == "" {
		outputDir = strings.TrimSuffix(inputPath, filepath.Ext(inputPath))
		// Avoid colliding with an extensionless input file.
		if outputDir == inputPath {
			outputDir += "_md"
		}
	}

	report, err := unpack.Unpack(inputPath, outputDir, options)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(stdout, report)
	}
	report.WriteSummary(stdout)
	return nil
}

// runPack executes the "pack" subcommand with quality validation and default output path derivation.
func runPack(flags *flag.FlagSet, args []string, stdout io.Writer) error {
	options := pack.Options{Version: version}
	flags.IntVar(&options.JPEGQuality, "jpeg-quality", 0, "")
	jsonOut := flags.Bool("j", false, "")

	inputPath, outputPath, err := parseArgs(flags, args)
	if err != nil {
		return err
	}

	// Quality 0 means disabled; otherwise must be in [1, 95].
	if options.JPEGQuality < 0 || options.JPEGQuality > 95 {
		return fmt.Errorf("%w: -jpeg-quality must be between 1 and 95", errUsage)
	}

	// Default output file: "book/" or "book.zip" -> "book.clean.epub".
	if outputPath == "" {
		absPath, err := filepath.Abs(inputPath) // inputPath might be "."
		if err != nil {
			return err
		}
		if strings.EqualFold(filepath.Ext(absPath), ".zip") {
			absPath = absPath[:len(absPath)-len(".zip")]
		}
		outputPath = absPath + ".clean.epub"
	}

	report, err := pack.Pack(inputPath, outputPath, options)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(stdout, report)
	}
	report.WriteSummary(stdout)
	return nil
}
