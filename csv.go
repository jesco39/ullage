package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

var nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugifySKU(name string) string {
	s := strings.ToUpper(strings.TrimSpace(nonAlnumRe.ReplaceAllString(strings.ToLower(name), "-")))
	s = strings.Trim(s, "-")
	if len(s) > 32 {
		s = strings.Trim(s[:32], "-")
	}
	if s == "" {
		return "BOTTLE"
	}
	return s
}

// parseSizeML accepts values like "750", "750ml", "750 mL", "1L", "1.75L", "700ml", "375 ml".
func parseSizeML(raw string) int {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 750
	}
	s = strings.ReplaceAll(s, " ", "")
	if strings.HasSuffix(s, "ml") {
		num := strings.TrimSuffix(s, "ml")
		if v, err := strconv.ParseFloat(num, 64); err == nil && v > 0 {
			return int(v + 0.5)
		}
	}
	if strings.HasSuffix(s, "l") {
		num := strings.TrimSuffix(s, "l")
		if v, err := strconv.ParseFloat(num, 64); err == nil && v > 0 {
			return int(v*1000 + 0.5)
		}
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil && v > 0 {
		if v <= 5 {
			// Treat bare values like "1" or "1.75" as liters.
			return int(v*1000 + 0.5)
		}
		return int(v + 0.5)
	}
	return 750
}

func parseBoolField(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "y", "opaque":
		return true
	default:
		return false
	}
}

func parseCatalogCSV(r io.Reader) ([]SKU, error) {
	reader := csv.NewReader(r)
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = -1

	header, err := reader.Read()
	if err != nil {
		if err == io.EOF {
			return nil, fmt.Errorf("csv file is empty")
		}
		return nil, fmt.Errorf("read csv header: %w", err)
	}

	colIndex := func(aliases ...string) int {
		for idx, h := range header {
			norm := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
			for _, a := range aliases {
				if norm == a {
					return idx
				}
			}
		}
		return -1
	}

	iCode := colIndex("sku_code", "sku", "code")
	iName := colIndex("name", "bottle", "bottle_name", "product", "spirit")
	iBrand := colIndex("brand", "distillery", "producer")
	iCat := colIndex("category", "type", "spirit_type")
	iSize := colIndex("size_ml", "size", "volume", "volume_ml")
	iOpaque := colIndex("is_opaque", "opaque")
	iNotes := colIndex("geometry_notes", "notes", "shape")
	iUPC := colIndex("upc", "barcode", "ean")

	if iName < 0 {
		return nil, fmt.Errorf("csv missing required column: name (also accepts bottle, bottle_name, product, spirit)")
	}

	field := func(row []string, idx int) string {
		if idx < 0 || idx >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[idx])
	}

	var skus []SKU
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read csv row: %w", err)
		}
		name := field(row, iName)
		if name == "" {
			continue
		}
		code := field(row, iCode)
		if code == "" {
			code = slugifySKU(name)
		}
		skus = append(skus, SKU{
			SKUCode:       code,
			Name:          name,
			Brand:         field(row, iBrand),
			Category:      field(row, iCat),
			SizeML:        parseSizeML(field(row, iSize)),
			IsOpaque:      parseBoolField(field(row, iOpaque)),
			GeometryNotes: field(row, iNotes),
			UPC:           field(row, iUPC),
		})
	}

	return skus, nil
}

func writeCatalogTemplateCSV(w io.Writer) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"sku_code", "name", "brand", "category", "size_ml", "is_opaque", "geometry_notes", "upc"}); err != nil {
		return err
	}
	samples := [][]string{
		{"BRB-WT101-750", "Wild Turkey 101 Bourbon", "Wild Turkey", "Bourbon", "750", "false", "Standard cylindrical bottle, slight taper at shoulder", ""},
		{"GIN-TANQ-750", "Tanqueray London Dry Gin", "Tanqueray", "Gin", "750", "false", "Green tinted glass, clear spirit", ""},
		{"TEQ-CA-REPO-750", "Clase Azul Reposado", "Clase Azul", "Tequila", "750", "true", "Opaque ceramic decanter, cannot see fill level", ""},
	}
	for _, row := range samples {
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func writeSessionInventoryCSV(w io.Writer, rows []SessionSummaryRow) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{
		"sku_code", "name", "brand", "category", "size_ml",
		"remaining", "bottles_counted", "ai_avg", "overridden_count",
	}); err != nil {
		return err
	}
	for _, r := range rows {
		if err := cw.Write([]string{
			r.SKUCode,
			r.Name,
			r.Brand,
			r.Category,
			strconv.Itoa(r.SizeML),
			fmt.Sprintf("%.1f", r.Remaining),
			strconv.Itoa(r.BottlesCounted),
			fmt.Sprintf("%.2f", r.AIAvg),
			strconv.Itoa(r.OverriddenCount),
		}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func writeSessionBenchmarkCSV(w io.Writer, rows []BenchmarkRow) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{
		"count_id", "session_id", "mode", "sku_code", "sku_name", "detected_name",
		"ai_estimate", "final_value", "abs_error", "confidence", "is_opaque",
		"was_overridden", "status", "latency_ms", "visual_cue",
	}); err != nil {
		return err
	}
	for _, r := range rows {
		if err := cw.Write([]string{
			strconv.FormatInt(r.CountID, 10),
			strconv.FormatInt(r.SessionID, 10),
			r.Mode,
			r.SKUCode,
			r.SKUName,
			r.DetectedName,
			fmt.Sprintf("%.1f", r.AIEstimate),
			fmt.Sprintf("%.1f", r.FinalValue),
			fmt.Sprintf("%.2f", r.AbsError),
			r.Confidence,
			strconv.FormatBool(r.IsOpaque),
			strconv.FormatBool(r.WasOverridden),
			r.Status,
			strconv.FormatInt(r.LatencyMS, 10),
			r.VisualCue,
		}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}
