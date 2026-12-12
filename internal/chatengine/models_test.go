package chatengine

import (
	"context"
	"testing"
	"time"
)

func TestCodexModelsWithoutStartingThread(t *testing.T) {
	path := fixtureCLI(t, `
while IFS= read -r msg; do
 case "$msg" in
 *'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
 *'"method":"initialized"'*) ;;
 *'"method":"model/list"'*) echo '{"id":2,"result":{"data":[{"model":"now","displayName":"Current"},{"model":"hidden","hidden":true}]}}';;
 *) exit 1;;
 esac
done`)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	models, err := (CodexEngine{Path: path}).Models(ctx, t.TempDir())
	if err != nil || len(models) != 1 || models[0].ID != "now" || models[0].Name != "Current" {
		t.Fatalf("models = %+v, %v", models, err)
	}
}

func TestAgyModelsReadsTabSeparatedChoices(t *testing.T) {
	path := fixtureCLI(t, `[ "$1" = models ] || exit 1
printf 'Fetching available models...\nmodel-id\tModel Name (High)\n'`)
	models, err := (AgyEngine{Path: path}).Models(t.Context(), t.TempDir())
	if err != nil || len(models) != 1 || models[0].ID != "model-id" || models[0].Name != "Model Name (High)" {
		t.Fatalf("models = %+v, %v", models, err)
	}
}
