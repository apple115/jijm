package layerdep_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"jijm/tools/archcheck/layerdep"
)

func TestAnalyzer(t *testing.T) {
	testdata := analysistest.TestData()
	analysistest.Run(t, testdata, layerdep.Analyzer,
		"jijm/internal/bot",
		"jijm/internal/git",
		"jijm/internal/hc",
		"jijm/internal/unregistered",
	)
}
