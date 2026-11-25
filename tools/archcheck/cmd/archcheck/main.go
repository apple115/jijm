// archcheck runs jijm's Clean Architecture go/analysis analyzers.
package main

import (
	"golang.org/x/tools/go/analysis/multichecker"

	"jijm/tools/archcheck/archaxiom"
	"jijm/tools/archcheck/forbidimp"
	"jijm/tools/archcheck/layerdep"
	"jijm/tools/archcheck/uithread"
)

func main() {
	multichecker.Main(
		layerdep.Analyzer,
		forbidimp.Analyzer,
		archaxiom.Analyzer,
		uithread.Analyzer,
	)
}
