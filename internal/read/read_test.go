package read

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/unicode"
)

// check makes sure that every block is a true stretch of the text.
func check(t testing.TB, d *Doc) {
	t.Helper()
	if !utf8.ValidString(d.Text) || len(d.Text) > MaxText+4096 || len(d.Blocks) > MaxBlocks {
		t.Fatalf("text %d bytes, %d blocks", len(d.Text), len(d.Blocks))
	}
	last := 0
	for _, b := range d.Blocks {
		if b.From < last || b.To <= b.From || b.To > len(d.Text) || !utf8.ValidString(d.Text[b.From:b.To]) {
			t.Fatalf("block %+v after %d", b, last)
		}
		last = b.To
	}
}

func must(t *testing.T, name, ctype string, raw []byte) *Doc {
	t.Helper()
	d, err := Any(name, ctype, raw)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	check(t, d)
	return d
}

func place(t *testing.T, d *Doc, words string) string {
	t.Helper()
	i := strings.Index(d.Text, words)
	if i < 0 {
		t.Fatalf("%q does not stand in %q", words, d.Text)
	}
	return d.Place(i, i+len(words))
}

func TestPDF(t *testing.T) {
	raw, err := os.ReadFile("testdata/ferry.pdf")
	if err != nil {
		t.Fatal(err)
	}
	d := must(t, "ferry.pdf", "application/pdf", raw)
	for words, want := range map[string]string{"412,300 passengers": "page 1", "€ 39.00": "page 1", "Schöne Grüße": "page 1", "the pier closes at 22:30": "page 2"} {
		if got := place(t, d, words); !strings.HasPrefix(got, want+",") {
			t.Errorf("%s: %s", words, got)
		}
	}
	// a damaged file says so or gives what can be read, and never takes long
	at := time.Now()
	for i := range 60 {
		cut := bytes.Clone(raw[:len(raw)*(i+1)/61])
		if i%2 == 0 {
			cut = bytes.Clone(raw)
			for j := i * 97; j < len(cut); j += 911 {
				cut[j] ^= 0x55
			}
		}
		if d, err := Any("x.pdf", "", cut); err == nil {
			check(t, d)
		}
	}
	if d := time.Since(at); d > 20*time.Second {
		t.Error("damaged files took", d)
	}
}

func TestBombs(t *testing.T) {
	at := time.Now()
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	for range 200 {
		_, _ = w.Write(bytes.Repeat([]byte(" "), 1<<20))
	}
	_ = w.Close()
	pdf := fmt.Sprintf("%%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R 2 0 R]/Count 9>>endobj\n3 0 obj<</Type/Page/Parent 2 0 R/Contents 4 0 R>>endobj\n4 0 obj<</Filter/FlateDecode/Length %d>>stream\n%s\nendstream endobj\ntrailer<</Root 1 0 R>>", z.Len(), z.String())
	if d, err := Any("bomb.pdf", "", []byte(pdf)); err == nil {
		t.Error("the packed page was read:", len(d.Text))
	}
	pack := func(files map[string]string) []byte {
		var b bytes.Buffer
		p := zip.NewWriter(&b)
		for _, n := range []string{"word/document.xml", "xl/workbook.xml", "xl/worksheets/sheet1.xml", "xl/_rels/workbook.xml.rels"} {
			if s, ok := files[n]; ok {
				f, _ := p.Create(n)
				_, _ = f.Write([]byte(s))
			}
		}
		_ = p.Close()
		return b.Bytes()
	}
	doc := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>` + strings.Repeat("a ", 50<<20) + `</w:t></w:r></w:p></w:body></w:document>`
	if d, err := Any("bomb.docx", "", pack(map[string]string{"word/document.xml": doc})); err == nil && !d.Cut {
		t.Error("100 MB of text were kept as if they were all")
	}
	if _, err := Any("deep.docx", "", pack(map[string]string{"word/document.xml": strings.Repeat("<a>", 1<<20)})); err == nil {
		t.Error("a document of brackets was read")
	}
	if d, err := Any("deep.html", "", []byte("<html>"+strings.Repeat("<div>", 200000)+"deep")); err == nil {
		check(t, d)
	}
	if _, err := Any("x.docx", "", []byte("PK\x03\x04 nothing")); err == nil {
		t.Error("a damaged package was read")
	}
	if _, err := Any("x.txt", "", make([]byte, MaxRaw+1)); err == nil {
		t.Error("more than 5 MB were read")
	}
	if d := time.Since(at); d > 40*time.Second {
		t.Error("took", d)
	}
}

func TestEncodings(t *testing.T) {
	enc := func(s string, e interface{ Bytes([]byte) ([]byte, error) }) []byte {
		b, err := e.Bytes([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, c := range []struct {
		name, ctype, want string
		raw               []byte
	}{
		{"a.txt", "", "Straße 12 € für Käse", enc("Straße 12 € für Käse", charmap.Windows1252.NewEncoder())},
		{"a.html", "text/html; charset=iso-8859-2", "Zażółć gęślą jaźń", append([]byte("<html><p>"), enc("Zażółć gęślą jaźń", charmap.ISO8859_2.NewEncoder())...)},
		{"a.html", "", "渡し船は一日六回", append([]byte(`<html><meta charset="shift_jis"><p>`), enc("渡し船は一日六回", japanese.ShiftJIS.NewEncoder())...)},
		{"a.txt", "", "паром 12 рейсов", enc("паром 12 рейсов", unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder())},
		{"a.txt", "text/plain; charset=koi8-r", "паром 12 рейсов", enc("паром 12 рейсов", charmap.KOI8R.NewEncoder())},
		{"a.txt", "text/plain; charset=iso-8859-1", "naïve 👩‍👩‍👧 é العربية", []byte("naïve 👩‍👩‍👧 é العربية")},
	} {
		if d := must(t, c.name, c.ctype, c.raw); !strings.Contains(d.Text, c.want) {
			t.Errorf("%s %s: %q", c.name, c.ctype, d.Text)
		}
	}
}

func TestPages(t *testing.T) {
	d := must(t, "", "text/html", []byte(`<!doctype html><title>Ferry prices</title><nav>Menu</nav><script>alert("no")</script><h2>Prices</h2><p>One trip costs <b>€ 2.80</b>.</p><p style="display:none">hidden words</p><p hidden>also hidden</p><table><tr><th>Ticket</th><th>Price</th></tr><tr><td>Month pass</td><td>€ 39.00</td></tr></table><a href="/next">Next page</a>`))
	if d.Title != "Ferry prices" || strings.Contains(d.Text, "alert") || strings.Contains(d.Text, "hidden") {
		t.Errorf("%q %q", d.Title, d.Text)
	}
	if !strings.Contains(d.Text, "One trip costs € 2.80.") {
		t.Error(d.Text)
	}
	if p := place(t, d, "€ 39.00"); p != "table 1, row 2, column “Price”" {
		t.Error(p)
	}
	if u := Under(d.Text, d.Blocks, strings.Index(d.Text, "One trip")); u != "Prices" {
		t.Error(u)
	}
	if len(d.Links) != 1 || d.Links[0].Href != "/next" {
		t.Error(d.Links)
	}
	c := must(t, "p.csv", "", []byte("Ticket;Price\r\nSingle;2,80\r\n\"Month; pass\";39,00\r\n"))
	if p := place(t, c, "39,00"); p != "row 3, column “Price”" {
		t.Error(p)
	}
	if _, err := Any("photo.png", "image/png", []byte("\x89PNG....")); err == nil {
		t.Error("a picture was read")
	}
}

func TestOffice(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	add := func(n, s string) { f, _ := z.Create(n); _, _ = f.Write([]byte(s)) }
	add("word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Costs</w:t></w:r></w:p><w:p><w:r><w:t xml:space="preserve">The pier </w:t></w:r><w:r><w:t>costs 90,000 €.</w:t></w:r></w:p><w:tbl><w:tr><w:tc><w:p><w:r><w:t>Part</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Sum</w:t></w:r></w:p></w:tc></w:tr><w:tr><w:tc><w:p><w:r><w:t>Wood</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>12,000</w:t></w:r></w:p></w:tc></w:tr></w:tbl></w:body></w:document>`)
	_ = z.Close()
	d := must(t, "pier.docx", "", b.Bytes())
	if !strings.Contains(d.Text, "The pier costs 90,000 €.") || Under(d.Text, d.Blocks, strings.Index(d.Text, "The pier")) != "Costs" {
		t.Errorf("%q", d.Text)
	}
	if p := place(t, d, "12,000"); !strings.HasSuffix(p, "row 2, column “Sum”") {
		t.Error(p)
	}
	b.Reset()
	z = zip.NewWriter(&b)
	add("xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Trips" sheetId="1" r:id="rId1"/></sheets></workbook>`)
	add("xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`)
	add("xl/sharedStrings.xml", `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Year</t></si><si><t>Passengers</t></si></sst>`)
	add("xl/worksheets/sheet1.xml", `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row><row r="2"><c r="A2"><v>2025</v></c><c r="C2"><v>204300</v></c></row></sheetData></worksheet>`)
	_ = z.Close()
	d = must(t, "trips.xlsx", "", b.Bytes())
	if p := place(t, d, "204300"); p != "sheet “Trips”, row 2, column “Passengers”" {
		t.Error(p)
	}
}

func FuzzAny(f *testing.F) {
	raw, _ := os.ReadFile("testdata/ferry.pdf")
	f.Add("a.pdf", raw[:4000])
	f.Add("a.pdf", []byte("%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n3 0 obj<</Type/Page/Parent 2 0 R/Contents 4 0 R/Resources<</Font<</F 5 0 R>>>>>>endobj\n4 0 obj<</Length 40>>stream\nBT /F 12 Tf 10 700 Td (Hello pier) Tj ET\nendstream endobj\n5 0 obj<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>endobj\ntrailer<</Root 1 0 R>>"))
	f.Add("a.html", []byte("<html><table><tr><td>a<td>b</table><p>x &amp; y"))
	f.Add("a.csv", []byte("a;b\n\"c;d\";e"))
	f.Add("a.txt", []byte("# head\nline \xff\x00"))
	f.Fuzz(func(t *testing.T, name string, b []byte) {
		if d, err := Any(name, "", b); err == nil {
			check(t, d)
			for _, x := range d.Blocks {
				_ = d.Place(x.From, x.To)
			}
		}
	})
}
