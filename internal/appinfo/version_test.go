package appinfo

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/egoist/mygo"
)

/** TestVersionHasOneSource 验证后备版本号与打包配置一致，并优先采用应用自身的版本。 */
func TestVersionHasOneSource(t *testing.T) {
	data, err := os.ReadFile("../../mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct{ Version string }
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if got := Version(); got != cfg.Version {
		t.Errorf("后备版本为 %q，mygo.json 为 %q", got, cfg.Version)
	}
	mygo.App.SetVersion("9.8.7")
	defer mygo.App.SetVersion("")
	if got := Version(); got != "9.8.7" {
		t.Errorf("应采用应用包的版本，实际为 %q", got)
	}
}
