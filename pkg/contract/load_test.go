package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func TestParseAndInspect(t *testing.T) {
	src := []byte(`variable "config" {
 type = object({ name = optional(string, "secret-default") })
 default = {}
 validation {
   condition = length(var.config.name) > 0
   error_message = "secret-message"
 }
}
variable "required" { type = string }
locals { answer = "secret-local" }
output "result" { value = local.answer }
`)
	m, ds := Parse("main.tf", src)
	if len(ds) != 0 {
		t.Fatalf("parse: %#v", ds)
	}
	v := m.Variables["config"]
	if !v.Default.GetAttr("name").RawEquals(cty.StringVal("secret-default")) || len(v.Rules) != 1 {
		t.Fatalf("bad variable: %#v", v)
	}
	if m.Variables["required"].Default != cty.NilVal {
		t.Fatal("required variable has default")
	}
	results := Inspect(m)
	if len(results) != 4 {
		t.Fatalf("inspect: %#v", results)
	}
	for _, r := range results {
		if strings.Contains(r.Message, "secret") {
			t.Fatal("leaked value")
		}
	}
}
func TestParseFailures(t *testing.T) {
	tests := []struct{ src, code string }{
		{`variable "x" { type = nonsense }`, "type"},
		{`variable "x" { default = var.y }`, "default"},
		{`variable "x" { validation { condition = var.y != "" error_message = "x" } }`, "parse"},
		{"variable \"x\" {\n validation {\n condition = var.y != \"\"\n error_message = \"x\"\n }\n}", "reference"},
		{"variable \"x\" {}\nvariable \"x\" {}", "duplicate"},
		{"locals { x = 1 }\nlocals { x = 2 }", "duplicate"},
	}
	for _, tt := range tests {
		_, ds := Parse("main.tf", []byte(tt.src))
		found := false
		for _, d := range ds {
			if d.Code == tt.code && d.Status == diagnostic.Error {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: %#v", tt.code, ds)
		}
	}
}
func TestLoadFiles(t *testing.T) {
	dir := t.TempDir()
	for n, s := range map[string]string{"a.tf": "variable \"x\" {}", "b.tf": "variable \"x\" {}", "override.tf": "", "extra.tf.json": "{}", ".hidden.tf": "variable \"z\" {}", "ignored.tf~": ""} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m, ds := Load(dir)
	if len(m.Variables) != 1 || len(ds) != 3 || ds[0].Code != "duplicate" || ds[1].Status != diagnostic.Unknown || ds[2].Status != diagnostic.Unknown {
		t.Fatalf("module %#v diagnostics %#v", m, ds)
	}
	_, ds = Parse("x.tf.json", []byte(`{}`))
	if len(ds) != 1 || ds[0].Status != diagnostic.Unknown {
		t.Fatal(ds)
	}
}
