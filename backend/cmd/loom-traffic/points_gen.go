//go:build ignore

// Writes points.csv, the Swiss motorways' junctions in driving order, from the
// national road location table (docs/traffic.md):
//
//	go run points_gen.go <folder of the table's .DAT files> > points.csv
package main

import (
	"encoding/csv"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type row map[string]string

func read(dir, name string) []row {
	raw, err := os.ReadFile(filepath.Join(dir, name+".DAT"))
	if err != nil {
		log.Fatal(err)
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(raw), "\ufeff")))
	r.Comma, r.LazyQuotes = ';', true
	records, err := r.ReadAll()
	if err != nil {
		log.Fatalf("%s: %v", name, err)
	}
	var out []row
	for _, rec := range records[1:] {
		m := row{}
		for i, field := range rec {
			m[records[0][i]] = field
		}
		out = append(out, m)
	}
	return out
}

func degrees(s string) string {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		log.Fatal(err)
	}
	return strconv.FormatFloat(v/1e5, 'f', 5, 64)
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run points_gen.go <folder>")
	}
	dir := os.Args[1]
	names, lines, next, prev := map[string]string{}, map[string]row{}, map[string]string{}, map[string]string{}
	for _, r := range read(dir, "NAMES") {
		names[r["NID"]] = r["NAME"]
	}
	for _, r := range slices.Concat(read(dir, "ROADS"), read(dir, "SEGMENTS")) {
		lines[r["LCD"]] = r
	}
	for _, r := range read(dir, "POFFSETS") {
		next[r["LCD"]], prev[r["LCD"]] = r["POS_OFF_LCD"], r["NEG_OFF_LCD"]
	}
	out := csv.NewWriter(os.Stdout)
	_ = out.Write([]string{"code", "road", "name", "next", "prev", "lat", "lon"})
	points := read(dir, "POINTS")
	slices.SortFunc(points, func(a, b row) int {
		x, _ := strconv.Atoi(a["LCD"])
		y, _ := strconv.Atoi(b["LCD"])
		return x - y
	})
	n := 0
	for _, p := range points {
		line := lines[p["SEG_LCD"]]
		if line == nil {
			line = lines[p["ROA_LCD"]]
		}
		if line == nil || !strings.HasPrefix(line["ROADNUMBER"], "A") {
			continue
		}
		c := p["LCD"]
		_ = out.Write([]string{c, line["ROADNUMBER"], names[p["N1ID"]], next[c], prev[c], degrees(p["YCOORD"]), degrees(p["XCOORD"])})
		n++
	}
	out.Flush()
	if err := out.Error(); err != nil {
		log.Fatal(err)
	}
	fmt.Fprintln(os.Stderr, n, "points")
}
