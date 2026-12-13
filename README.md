# epubmd

EPUB -> sade Markdown arşivi -> temiz EPUB.

## Akış

    ./epubmd unpack kitap.epub klasor     # klasor/book.md, images/, removed.md
    # book.md'yi gözden geçir, düzelt
    ./epubmd pack klasor kitap.temiz.epub
    cd klasor && zip -r ../kitap.zip book.md images    # arşiv; pack bunu da okur

Seçenekler (dosya adlarından önce yazılır):

- `-map sınıf=eylem,...` : kitaba özel sınıfları anlamlandırır.
  Eylemler: break, quote, epigraph, center, right, plain, h1, h2, h3, drop.
  `unpack`, CSS'te tanımsız sınıfları örnek cümleyle listeler.
- `-keep-all` : kitap dışı sayılan sayfaları da book.md'de tutar.
- `-no-small-images` : yüksekliği 80 px ve altındaki süs resimlerini atlar.

`unpack`, var olan bir book.md'nin üstüne yazmaz.

## Biçim

| Yazım | Anlamı |
|---|---|
| `---` (dosya başında) | title, author, language, series, publisher, identifier, cover |
| `# Başlık` | kısım |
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

Bilerek atılanlar: CSS, fontlar, sayfa numarası çapaları, bağlantılar
(dipnot dışındakiler), drop cap, eski içindekiler sayfası.
DRM'li EPUB desteklenmez.
