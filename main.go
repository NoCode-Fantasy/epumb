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

const version = "dev"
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

// seçenekleri okur, girdi ve çıktı yollarını döndürür (çıktı boş olabilir).
// Go'nun flag paketi ilk dosya adında durur; "pack kitap -jpeg-quality 75" de
// çalışsın diye dosya adını kenara alıp kalanını yeniden okutuyoruz.
func parseArgs(flags *flag.FlagSet, args []string) (input, output string, err error) {
	var paths []string
	for len(args) > 0 {
		if err := flags.Parse(args); err != nil {
			return "", "", fmt.Errorf("%w: %v", errUsage, err)
		}
		if args = flags.Args(); len(args) > 0 {
			paths, args = append(paths, args[0]), args[1:]
		}
	}
	if len(paths) < 1 || len(paths) > 2 {
		return "", "", errUsage
	}
	paths = append(paths, "") // çıktı verilmediyse paths[1] boş kalsın
	return paths[0], paths[1], nil
}

func run(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	switch command {
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil

	case "version", "--version":
		fmt.Println("epubmd", version)
		return nil

	case "unpack":
		options := Options{Map: map[string]string{}}
		classMap := flags.String("map", "", "")
		flags.BoolVar(&options.KeepAll, "keep-all", false, "")
		flags.BoolVar(&options.NoSmall, "no-small-images", false, "")
		flags.BoolVar(&options.Fonts, "fonts", false, "")
		input, output, err := parseArgs(flags, args[1:])
		if err != nil {
			return err
		}
		// "extract=break,poem=quote" biçimindeki -map değeri
		for _, pair := range strings.Split(*classMap, ",") {
			if pair == "" {
				continue
			}
			class, action, found := strings.Cut(pair, "=")
			if !found || !actions[action] {
				return fmt.Errorf("%w: geçersiz -map girdisi %q", errUsage, pair)
			}
			options.Map[class] = action
		}
		if output == "" { // kitap.epub -> kitap
			output = strings.TrimSuffix(input, filepath.Ext(input))
			if output == input { // uzantısız girdi: dosyayla çakışmasın
				output += "_md"
			}
		}
		return Unpack(input, output, options)

	case "pack":
		var options PackOptions
		flags.IntVar(&options.JPEGQuality, "jpeg-quality", 0, "")
		input, output, err := parseArgs(flags, args[1:])
		if err != nil {
			return err
		}
		if options.JPEGQuality < 0 || options.JPEGQuality > 95 {
			return fmt.Errorf("%w: -jpeg-quality 1-95 arası olmalı", errUsage)
		}
		if output == "" { // kitap/ ya da kitap.zip -> kitap.clean.epub
			fullPath, err := filepath.Abs(input) // input "." olabilir
			if err != nil {
				return err
			}
			output = strings.TrimSuffix(fullPath, ".zip") + ".clean.epub"
		}
		return Pack(input, output, options)
	}
	return fmt.Errorf("%w: bilinmeyen komut %q", errUsage, command)
}
