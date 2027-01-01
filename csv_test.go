package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseCatalogCSVFlexibleHeadersAndSizes(t *testing.T) {
	input := "\ufeffBottle,Producer,Spirit Type,Size,Opaque,SKU,Notes\n" +
		"Blanton's Single Barrel,Buffalo Trace,Bourbon,750ml,no,BRB-BLAN,Round decanter\n" +
		"Hendrick's Gin,William Grant,Gin,1L,false,,Dark green glass\n" +
		"Clase Azul Reposado,Clase Azul,Tequila,1.75L,yes,,Ceramic\n" +
		",Empty,Row,750,,,\n"

	skus, err := parseCatalogCSV(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parseCatalogCSV: %v", err)
	}
	if len(skus) != 3 {
		t.Fatalf("expected 3 skus, got %d", len(skus))
	}
	if skus[0].SKUCode != "BRB-BLAN" || skus[0].SizeML != 750 || skus[0].IsOpaque {
		t.Fatalf("unexpected sku[0]: %+v", skus[0])
	}
	if skus[1].SizeML != 1000 || skus[1].SKUCode == "" {
		t.Fatalf("unexpected sku[1]: %+v", skus[1])
	}
	if skus[2].SizeML != 1750 || !skus[2].IsOpaque {
		t.Fatalf("unexpected sku[2]: %+v", skus[2])
	}
}

func TestParseCatalogCSVMissingNameColumn(t *testing.T) {
	_, err := parseCatalogCSV(strings.NewReader("sku,brand,size\nA,B,750\n"))
	if err == nil {
		t.Fatal("expected error for missing name column")
	}
}

func TestWriteCSVs(t *testing.T) {
	var tpl bytes.Buffer
	if err := writeCatalogTemplateCSV(&tpl); err != nil {
		t.Fatalf("writeCatalogTemplateCSV: %v", err)
	}
	if !strings.Contains(tpl.String(), "sku_code,name,brand,category,size_ml,is_opaque") {
		t.Fatalf("unexpected template header: %s", tpl.String())
	}

	var inv bytes.Buffer
	err := writeSessionInventoryCSV(&inv, []SessionSummaryRow{
		{SKUCode: "BRB-1", Name: "Buffalo Trace", Brand: "Buffalo Trace", Category: "Bourbon", SizeML: 750, Remaining: 1.4, BottlesCounted: 2, AIAvg: 0.75, OverriddenCount: 1},
	})
	if err != nil {
		t.Fatalf("writeSessionInventoryCSV: %v", err)
	}
	if !strings.Contains(inv.String(), "BRB-1,Buffalo Trace,Buffalo Trace,Bourbon,750,1.4,2,0.75,1") {
		t.Fatalf("unexpected inventory csv: %s", inv.String())
	}

	var bench bytes.Buffer
	err = writeSessionBenchmarkCSV(&bench, []BenchmarkRow{
		{CountID: 7, SessionID: 1, Mode: "shelf", SKUCode: "GIN-1", SKUName: "Tanqueray", DetectedName: "Tanqueray", AIEstimate: 0.5, FinalValue: 0.6, AbsError: 0.1, Confidence: "medium", IsOpaque: false, WasOverridden: true, Status: "confirmed", LatencyMS: 1850, VisualCue: "mid label"},
	})
	if err != nil {
		t.Fatalf("writeSessionBenchmarkCSV: %v", err)
	}
	if !strings.Contains(bench.String(), "7,1,shelf,GIN-1,Tanqueray,Tanqueray,0.5,0.6,0.10,medium,false,true,confirmed,1850,mid label") {
		t.Fatalf("unexpected benchmark csv: %s", bench.String())
	}
}
