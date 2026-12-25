package contract

import (
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
)

// Every row was planned by Terraform 1.14.6 and OpenTofu 1.9.1, except those marked
// "source", which need a provider or a newer engine and follow the engines' code.
func TestUndeclaredNamesInOtherPlaces(t *testing.T) {
	const (
		one   = "resource \"terraform_data\" \"n\" {\n  for_each = toset([\"0\"])\n}\n"
		check = "check \"c\" {\n  data \"terraform_remote_state\" \"a\" {\n    backend = \"local\"\n    %s\n  }\n  assert {\n    condition = true\n    error_message = \"x\"\n  }\n}\n"
	)
	block := func(head, body string) string { return head + " {\n  " + body + "\n}\n" }
	resource := func(body string) string { return block(`resource "terraform_data" "a"`, body) }
	for name, tt := range map[string]struct {
		src     string
		missing string // the name reported, or nothing
	}{
		"quoted in a resource":               {resource(`depends_on = ["var.none"]`), "var.none"},
		"quoted after a good one":            {resource(`depends_on = ["var.x", terraform_data.b, "local.none"]`), "local.none"},
		"quoted with an attribute":           {resource(`depends_on = ["var.none.a"]`), "var.none"},
		"quoted in a resource with no copy":  {resource("count = 0\n  depends_on = [\"var.none\"]"), "var.none"},
		"quoted in an output":                {block(`output "o"`, "value = 1\n  depends_on = [\"local.none\"]"), "local.none"},
		"quoted in a data source":            {block(`data "terraform_remote_state" "a"`, "backend = \"local\"\n  depends_on = [\"var.none\"]"), "var.none"},
		"quoted in a module":                 {block(`module "m"`, "source = \"./m\"\n  depends_on = [\"var.none\"]"), "var.none"},
		"quoted in the data source of check": {strings.Replace(check, "%s", `depends_on = ["var.none"]`, 1), "var.none"},
		"not quoted":                         {resource("depends_on = [var.none]"), "var.none"},
		"quoted and declared":                {resource(`depends_on = ["var.x", "local.l", "terraform_data.b"]`), ""},
		"text in another argument":           {resource("input = [\"var.none\"]\n  triggers_replace = { depends_on = [\"var.none\"] }"), ""},
		"source: a provider's own argument":  {block(`resource "google_cloud_run_v2_service" "a"`, "template {\n    containers {\n      depends_on = [\"var.none\"]\n    }\n  }"), ""},

		"import id":                        {resource("") + block("import", "to = terraform_data.a\n  id = var.none"), "var.none"},
		"import id in a template":          {resource("") + block("import", "to = terraform_data.a\n  id = \"a-${local.none}\""), "local.none"},
		"import identity":                  {resource("") + block("import", "to = terraform_data.a\n  identity = { id = var.none }"), "var.none"},
		"import for_each":                  {one + block("import", "for_each = var.none\n  to = terraform_data.n[each.key]\n  id = \"x\""), "var.none"},
		"import key":                       {one + block("import", "to = terraform_data.n[var.none]\n  id = \"x\""), "var.none"},
		"import key of a module":           {block("import", "to = module.m[local.none].terraform_data.z\n  id = \"x\""), "local.none"},
		"import with declared names":       {resource("") + block("import", "to = terraform_data.a\n  id = var.x"), ""},
		"import with a for that binds var": {one + block("import", "for_each = { for var in [\"0\"] : var => var }\n  to = terraform_data.n[each.key]\n  id = each.value"), ""},
		// The engines read the id once for each item, here never.
		"import id beside an empty for_each": {one + block("import", "for_each = toset([])\n  to = terraform_data.n[each.key]\n  id = var.none"), ""},
		"source: an address is no local":     {block("import", "to = local.b\n  id = \"x\"\n  provider = local.c"), ""},

		"key of a provider":                     {resource("provider = terraform.a[var.none]"), "var.none"},
		"source: key of a module's provider":    {block(`module "m"`, "source = \"./m\"\n  providers = { terraform = terraform.a[var.none] }"), "var.none"},
		"source: a provider that is called var": {resource("provider = local.b") + block(`module "m"`, "source = \"./m\"\n  providers = { local = local.b }"), ""},
		"source: ephemeral":                     {block(`ephemeral "random_password" "a"`, "length = var.none"), "var.none"},
		"source: provider used by ephemeral":    {block(`provider "random"`, "x = var.none") + block(`ephemeral "random_password" "a"`, "length = 1"), "var.none"},
	} {
		src := strVar(`var.x != ""`) + "locals {\n  l = 1\n}\n" + block(`resource "terraform_data" "b"`, "") + tt.src
		m := parsed(t, src)
		r := TestInputs(m, suiteOf(t, "variables: {x: {accept: [a]}}"))[0]
		if tt.missing == "" {
			if r.Status != diagnostic.Pass {
				t.Errorf("%s: %v", name, r)
			}
			continue
		}
		if r.Status != diagnostic.Error || r.Code != "module" || !strings.HasPrefix(r.Message, tt.missing+" is not declared") || r.Range.Start.Line == 0 {
			t.Errorf("%s: %v, want an error that names %s", name, r, tt.missing)
		}
	}
}
