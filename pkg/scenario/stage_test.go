package scenario

import (
	"path/filepath"
	"testing"

	"github.com/gruntwork-io/terratest/modules/k8s/v2"
	"github.com/gruntwork-io/terratest/modules/terraform/v2"
	tfjson "github.com/hashicorp/terraform-json"
	"github.com/stretchr/testify/assert"
)

func TestChangedResources(t *testing.T) {
	changes := []*tfjson.ResourceChange{
		{Address: "new", Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionCreate}}},
		{Address: "old", Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionDelete}}},
		{Address: "edit", Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionUpdate}}},
		{Address: "replace", Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionDelete, tfjson.ActionCreate}}},
		{Address: "replaceFirst", Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionCreate, tfjson.ActionDelete}}},
		{Address: "same", Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionNoop}}},
		{Address: "data", Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionRead}}},
	}
	assert.Equal(t, map[string]bool{
		"new": true, "old": true, "edit": true, "replace": true, "replaceFirst": true,
	}, changedResources(changes))
}

func TestPlanHasChanges(t *testing.T) {
	noop := &tfjson.ResourceChange{Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionNoop}}}
	update := &tfjson.ResourceChange{Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionUpdate}}}
	assert.False(t, planHasChanges(nil))
	assert.False(t, planHasChanges([]*tfjson.ResourceChange{noop}))
	assert.True(t, planHasChanges([]*tfjson.ResourceChange{noop, update}))
}

type assertionRecorder struct{ failed bool }

func (r *assertionRecorder) Errorf(string, ...any) { r.failed = true }

func TestJSONPathSlice(t *testing.T) {
	tc := JSONPathTestCases{JSONPathToCompare: "{.tags[*]}", TestType: ShouldBeEqual}
	var result []any
	k8s.UnmarshalJSONPath(t, []byte(`{"tags":["blue","red"]}`), tc.JSONPathToCompare, &result)

	tc.ExpectedValue = []any{"blue", "red"}
	assertJSONPathResult(t, tc, result)

	tc.ExpectedValue = []any{"blue", "yellow"}
	var mismatch assertionRecorder
	assertJSONPathResult(&mismatch, tc, result)
	assert.True(t, mismatch.failed, "different second JSONPath match must fail the assertion")
}

func TestPlanOptions(t *testing.T) {
	opts := &terraform.Options{TerraformDir: "module"}
	var path string
	t.Run("implicit", func(t *testing.T) {
		local := planOptions(t, opts)
		path = local.PlanFilePath
		assert.True(t, filepath.IsAbs(path))
		assert.DirExists(t, filepath.Dir(path))
		assert.Equal(t, opts.TerraformDir, local.TerraformDir)
		assert.Empty(t, opts.PlanFilePath)
	})
	assert.NoDirExists(t, filepath.Dir(path))
	opts.PlanFilePath = "custom.tfplan"
	assert.Equal(t, "custom.tfplan", planOptions(t, opts).PlanFilePath)
}

func TestJSONPathNull(t *testing.T) {
	tc := JSONPathTestCases{JSONPathToCompare: "{.tag}", TestType: ShouldBeEqual}
	var result []any
	k8s.UnmarshalJSONPath(t, []byte(`{"tag":null}`), tc.JSONPathToCompare, &result)
	assertJSONPathResult(t, tc, result)

	tc.ExpectedValue = "blue"
	var mismatch assertionRecorder
	assertJSONPathResult(&mismatch, tc, result)
	assert.True(t, mismatch.failed, "null must not equal a string")
}

func TestJSONPathMissing(t *testing.T) {
	tc := JSONPathTestCases{JSONPathToCompare: "{.tag}", TestType: ShouldBeEqual, ExpectedValue: "blue"}
	var missing assertionRecorder
	assertJSONPathResult(&missing, tc, []any{})
	assert.True(t, missing.failed)
}
