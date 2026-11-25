package forbidimp_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"jijm/tools/archcheck/forbidimp"
)

func TestAnalyzer(t *testing.T) {
	testdata := analysistest.TestData()
	analysistest.Run(t, testdata, forbidimp.Analyzer,
		"jijm/internal/doc",
		"jijm/internal/app",
		"jijm/internal/platform",
	)
}
