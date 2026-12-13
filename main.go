// epubmd: EPUB -> sade Markdown arşivi -> temiz EPUB.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const usage = `kullanım:
  epubmd unpack [seçenekler] kitap.epub [klasör]
  epubmd pack   [seçenekler] klasör|arşiv.zip [çıktı.epub]
  epubmd version

unpack seçenekleri:
  -map sınıf=eylem,...  break, quote, epigraph, center, right, plain, h1, h2, h3, drop
  -keep-all             kitap dışı sayılan sayfaları da tut
  -no-small-images      küçük süs resimlerini atla
  -fonts                gömülü fontları fonts/ klasörüne çıkar

pack seçenekleri:
  -jpeg-quality N       JPEG'leri N (1-95) kalitesiyle küçült (kayıplı; varsayılan: dokunma)
`

// version derlemede -X main.version=... ile verilir.
var version = "dev"

var errUsage = errors.New("hatalı kullanım")

func main() {
	err := run(os.Args[1:])
	switch {
	case errors.Is(err, errUsage):
		fmt.Fprintf(os.Stderr, "%v\n\n%s", err, usage)
		os.Exit(2)
	case err != nil:
		fmt.Fprintln(os.Stderr, "hata:", err)
		os.Exit(1)
	}
}

// parse, seçeneklerin dosya adlarından sonra da yazılabilmesine izin verir.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, fmt.Errorf("%w: %v", errUsage, err)
		}
		if args = fs.Args(); len(args) == 0 {
			break
		}
		rest, args = append(rest, args[0]), args[1:]
	}
	if len(rest) < 1 || len(rest) > 2 {
		return nil, errUsage
	}
	return append(rest, "")[:2], nil
}

func run(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	case "version", "--version":
		fmt.Println("epubmd", version)
		return nil
	case "unpack":
		opt := Options{Map: map[string]string{}}
		mapping := fs.String("map", "", "")
		fs.BoolVar(&opt.KeepAll, "keep-all", false, "")
		fs.BoolVar(&opt.NoSmall, "no-small-images", false, "")
		fs.BoolVar(&opt.Fonts, "fonts", false, "")
		pos, err := parse(fs, args[1:])
		if err != nil {
			return err
		}
		for _, kv := range strings.Split(*mapping, ",") {
			if kv == "" {
				continue
			}
			k, v, ok := strings.Cut(kv, "=")
			if !ok || !actions[v] {
				return fmt.Errorf("%w: geçersiz -map girdisi %q", errUsage, kv)
			}
			opt.Map[k] = v
		}
		in, out := pos[0], pos[1]
		if out == "" {
			out = strings.TrimSuffix(in, filepath.Ext(in))
			if out == in {
				out = in + "_md"
			}
		}
		return Unpack(in, out, opt)
	case "pack":
		var opt PackOptions
		fs.IntVar(&opt.JPEGQuality, "jpeg-quality", 0, "")
		pos, err := parse(fs, args[1:])
		if err != nil {
			return err
		}
		if opt.JPEGQuality < 0 || opt.JPEGQuality > 95 {
			return fmt.Errorf("%w: -jpeg-quality 1-95 arası olmalı", errUsage)
		}
		in, out := pos[0], pos[1]
		if out == "" {
			abs, err := filepath.Abs(in)
			if err != nil {
				return err
			}
			out = strings.TrimSuffix(abs, ".zip") + ".clean.epub"
		}
		return Pack(in, out, opt)
	}
	return fmt.Errorf("%w: bilinmeyen komut %q", errUsage, args[0])
}
