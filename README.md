# epubmd

EPUB -> sade Markdown arşivi -> temiz EPUB.

## Kurulum

Go 1.24+ gerekir.

    go mod tidy      # ilk seferde: bağımlılığı indirir, go.sum üretir
    make test
    make build

`go mod tidy` sonrasında `go.mod` ve `go.sum` dosyalarını depoya ekle.
Tek dış bağımlılık `golang.org/x/net/html`.

## Akış

    ./epubmd unpack kitap.epub klasor     # klasor/book.md, images/, removed.md
    # book.md'yi gözden geçir, düzelt
    ./epubmd pack klasor kitap.temiz.epub
    cd klasor && zip -r ../kitap.zip book.md images    # arşiv; pack bunu da okur

### unpack seçenekleri

| Seçenek | İşlev |
|---|---|
| `-map sınıf=eylem,...` | Kitaba özel CSS sınıfını anlamlandırır: break, quote, epigraph, center, right, plain, h1, h2, h3, drop |
| `-keep-all` | Kitap dışı sayılan sayfaları da `book.md`'de tutar |
| `-no-small-images` | 80 px ve daha alçak süs resimlerini atlar |
| `-fonts` | Gömülü fontları `fonts/` klasörüne çıkarır |

`unpack`, CSS'te tanımsız sınıfları örnek cümleyle listeler; `-map` kararını
buna bakarak ver. Var olan bir `book.md`'nin üstüne yazmaz.

### pack seçenekleri

| Seçenek | İşlev |
|---|---|
| `-jpeg-quality N` | JPEG'leri N (1-95) kalitesiyle yeniden kodlar. **Kayıplıdır**; 75-85 makul |

`SOURCE_DATE_EPOCH` verilirse aynı girdi bayt bayt aynı EPUB'u üretir.

## Üretilen EPUB

    mimetype
    META-INF/container.xml
    OEBPS/content.opf
    OEBPS/toc.ncx
    OEBPS/text/      cover.xhtml, toc.xhtml, ch001.xhtml ...
    OEBPS/styles/    style.css
    OEBPS/images/
    OEBPS/fonts/     yalnız klasörde font varsa

İçindekilerin ilk girdisi kitabın adıdır ve kapağa döner.

`fonts/` içine tek bir font ailesi koyarsan tüm kitap onu kullanır. Kalınlık ve
italik dosya adından anlaşılır (`Ad-Regular`, `-Bold`, `-Italic`, `-BoldItalic`).

## Boyut

EPUB yalnız "stored" ve "deflate" yöntemlerine izin verir. Deflate en yüksek
düzeyde kullanılır, ama metinde kazancı küçüktür. Asıl yeri resimler kaplar;
onları küçültmenin yolu `-jpeg-quality`.

## Biçim

| Yazım | Anlamı |
|---|---|
| `---` (dosya başında) | title, author, language, series, series_index, publisher, identifier, cover |
| `# Başlık` | kısım (ve sondaki ekler) |
| `## Başlık` | bölüm |
| `### Başlık` | alt başlık |
| boş satır | paragraf sonu |
| satır sonunda `\` | paragraf içinde satır kırma |
| `_italik_`, `**kalın**` | |
| `<u>`, `<sup>`, `<sub>` | altı çizili, üst ve alt simge |
| `* * *` | sahne geçişi |
| `---` (metin içinde) | sayfa sonu |
| `::: epigraph` ... `:::` | ayrıca `quote`, `center`, `right` |
| `![](images/x.jpg)` | resim |
| `metin[^1]` ve `[^1]: not` | dipnot |
| `- madde` | liste |
| `\| a \| b \|` | tablo satırı |

Düz metindeki `*`, `_` ve `\` karakterleri `\` ile kaçırılır.

## Sınırlar

- Bilerek atılanlar: kitabın CSS'i, sayfa numarası çapaları, dipnot dışındaki
  bağlantılar, drop cap, eski içindekiler sayfası.
- DRM'li EPUB desteklenmez. Karıştırılmış (obfuscated) fontlar çıkarılmaz.
- Sezgiler yayıneviden yayınevine yanılabilir; `removed.md` ve `book.md`'ye bak.
