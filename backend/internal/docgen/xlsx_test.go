package docgen

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strings"
	"testing"
)

func TestXLSXGeneratorWritesRows(t *testing.T) {
	gen := XLSXGenerator{}
	var out bytes.Buffer
	meta, err := gen.Generate(GenerateRequest{
		Filename: "sales.xlsx",
		Payload: map[string]any{
			"rows": []any{
				[]any{"Region", "Revenue", "Active", "Note"},
				[]any{"CH", float64(42), true, nil},
				[]any{" <R&D> ", 1.5, false, map[string]any{"a": "b"}},
			},
		},
	}, &out)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	if meta.Extension != "xlsx" || meta.MIMEType != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" || out.Len() == 0 {
		t.Fatalf("meta = %#v len = %d", meta, out.Len())
	}

	assertConsistentPackage(t, out.Bytes())
	sheet := zipEntry(t, out.Bytes(), "xl/worksheets/sheet1.xml")
	for _, want := range []string{
		`<dimension ref="A1:D3"/>`,
		`<c r="A2" t="inlineStr"><is><t xml:space="preserve">CH</t></is></c>`,
		`<c r="B2"><v>42</v></c>`,
		`<c r="C2" t="b"><v>1</v></c>`,
		`<c r="A3" t="inlineStr"><is><t xml:space="preserve"> &lt;R&amp;D&gt; </t></is></c>`,
	} {
		if !strings.Contains(sheet, want) {
			t.Fatalf("sheet1.xml lacks %s:\n%s", want, sheet)
		}
	}
	if strings.Contains(sheet, `r="D2"`) {
		t.Fatalf("null cell written:\n%s", sheet)
	}
}

func TestXLSXGeneratorTypesCSVCells(t *testing.T) {
	gen := XLSXGenerator{}
	var out bytes.Buffer
	_, err := gen.Generate(GenerateRequest{
		Filename: "csv.xlsx",
		Payload:  map[string]any{"csvData": "name,value\nalpha, 7 \nbeta,NaN\n"},
	}, &out)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	sheet := zipEntry(t, out.Bytes(), "xl/worksheets/sheet1.xml")
	for _, want := range []string{
		`<c r="B2"><v>7</v></c>`,
		`<c r="B3" t="inlineStr"><is><t xml:space="preserve">NaN</t></is></c>`,
	} {
		if !strings.Contains(sheet, want) {
			t.Fatalf("sheet1.xml lacks %s:\n%s", want, sheet)
		}
	}
}

func TestXLSXCellName(t *testing.T) {
	cases := map[[2]int]string{
		{1, 1}: "A1", {27, 3}: "AA3", {maxXLSXColumns, 5000}: "XFD5000",
	}
	for in, want := range cases {
		if got := xlsxCellName(in[0], in[1]); got != want {
			t.Fatalf("xlsxCellName(%d, %d) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

// assertConsistentPackage checks what a spreadsheet reader resolves: every
// part is well-formed and has a content type, every override and relationship
// target exists, and the worksheet children keep the schema's sequence.
func assertConsistentPackage(t *testing.T, data []byte) {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("NewReader() error = %v", err)
	}
	parts := map[string]bool{}
	for _, file := range reader.File {
		parts[file.Name] = true
	}

	var types struct {
		Defaults []struct {
			Extension string `xml:"Extension,attr"`
		} `xml:"Default"`
		Overrides []struct {
			PartName string `xml:"PartName,attr"`
		} `xml:"Override"`
	}
	if err := xml.Unmarshal([]byte(zipEntry(t, data, "[Content_Types].xml")), &types); err != nil {
		t.Fatalf("[Content_Types].xml: %v", err)
	}
	typed := map[string]bool{}
	for _, override := range types.Overrides {
		name := strings.TrimPrefix(override.PartName, "/")
		if !parts[name] {
			t.Fatalf("content type override for missing part %s", override.PartName)
		}
		typed[name] = true
	}
	extensions := map[string]bool{}
	for _, def := range types.Defaults {
		extensions[def.Extension] = true
	}
	for name := range parts {
		if name != "[Content_Types].xml" && !typed[name] && !extensions[strings.TrimPrefix(path.Ext(name), ".")] {
			t.Fatalf("part %s has no content type", name)
		}
	}

	for name := range parts {
		if !strings.HasSuffix(name, ".rels") {
			continue
		}
		var rels struct {
			Relationships []struct {
				Target string `xml:"Target,attr"`
			} `xml:"Relationship"`
		}
		if err := xml.Unmarshal([]byte(zipEntry(t, data, name)), &rels); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// "xl/_rels/workbook.xml.rels" resolves relative to "xl/".
		base := path.Dir(path.Dir(name))
		for _, rel := range rels.Relationships {
			if target := path.Join(base, rel.Target); !parts[target] {
				t.Fatalf("%s targets missing part %s", name, target)
			}
		}
	}

	for name := range parts {
		decoder := xml.NewDecoder(strings.NewReader(zipEntry(t, data, name)))
		var children []string
		depth := 0
		for {
			token, err := decoder.Token()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("%s is not well-formed: %v", name, err)
			}
			switch el := token.(type) {
			case xml.StartElement:
				if depth == 1 {
					children = append(children, el.Name.Local)
				}
				depth++
			case xml.EndElement:
				depth--
			}
		}
		if got := strings.Join(children, ","); name == "xl/worksheets/sheet1.xml" && got != "dimension,sheetViews,sheetData" {
			t.Fatalf("worksheet children = %s", got)
		}
	}
}
