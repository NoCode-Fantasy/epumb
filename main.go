// epubmd: EPUB -> sade Markdown arşivi -> temiz EPUB.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

const usage = `kullanım:
  epubmd unpack [-map sınıf=eylem,...] [-keep-all] [-no-small-images] kitap.epub [klasör]
  epubmd pack klasör|arşiv.zip [çıktı.epub]

eylemler: break (sahne geçişi), quote, epigraph, center, right, plain, h1, h2, h3, drop`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "hata:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("komut yok\n%s", usage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "unpack":
		opt := Options{Map: map[string]string{}}
		mapping := fs.String("map", "", "sınıf=eylem listesi")
		fs.BoolVar(&opt.KeepAll, "keep-all", false, "kitap dışı bölümleri de tut")
		fs.BoolVar(&opt.NoSmall, "no-small-images", false, "küçük süs resimlerini atla")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		for _, kv := range strings.Split(*mapping, ",") {
			if kv == "" {
				continue
			}
			k, v, ok := strings.Cut(kv, "=")
			if !ok || !actions[v] {
				return fmt.Errorf("geçersiz -map girdisi %q", kv)
			}
			opt.Map[k] = v
		}
		if fs.NArg() < 1 || fs.NArg() > 2 {
			return fmt.Errorf("%s", usage)
		}
		in, out := fs.Arg(0), fs.Arg(1)
		if out == "" {
			out = strings.TrimSuffix(in, ".epub")
		}
		return Unpack(in, out, opt)
	case "pack":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 || fs.NArg() > 2 {
			return fmt.Errorf("%s", usage)
		}
		in, out := fs.Arg(0), fs.Arg(1)
		if out == "" {
			out = strings.TrimSuffix(strings.TrimRight(in, "/"), ".zip") + ".clean.epub"
		}
		return Pack(in, out)
	}
	return fmt.Errorf("bilinmeyen komut %q\n%s", args[0], usage)
}
