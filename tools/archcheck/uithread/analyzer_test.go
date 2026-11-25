package uithread_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"jijm/tools/archcheck/uithread"
)

func TestAnalyzer(t *testing.T) {
	testdata := analysistest.TestData()
	analysistest.Run(t, testdata, uithread.Analyzer, "jijm/internal/app")
}
