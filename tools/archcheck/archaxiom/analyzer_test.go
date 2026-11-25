package archaxiom_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"jijm/tools/archcheck/archaxiom"
)

func TestAnalyzer(t *testing.T) {
	testdata := analysistest.TestData()
	analysistest.Run(t, testdata, archaxiom.Analyzer,
		"jijm/internal/app",
		"jijm/internal/remote",
	)
}
