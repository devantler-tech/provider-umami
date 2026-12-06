// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package apis_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"
)

const group = "umami.m.crossplane.io"

// A crd validates objects of one kind as the API server does on create:
// defaulting, pruning of unknown fields, OpenAPI schema validation and the
// CEL rules (x-kubernetes-validations).
type crd struct {
	structural *structuralschema.Structural
	schema     validation.SchemaValidator
	cel        *cel.Validator
}

// loadCRDs reads the generated CRDs, keyed by apiVersion and kind.
func loadCRDs(t *testing.T) map[string]*crd {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "package", "crds", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no CRDs found under package/crds: %v", err)
	}
	out := map[string]*crd{}
	for _, f := range files {
		data, err := os.ReadFile(f) //nolint:gosec // Test fixture paths from the repository.
		if err != nil {
			t.Fatal(err)
		}
		def := &apiextensionsv1.CustomResourceDefinition{}
		if err := yaml.UnmarshalStrict(data, def); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, v := range def.Spec.Versions {
			internal := &apiextensions.JSONSchemaProps{}
			if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v.Schema.OpenAPIV3Schema, internal, nil); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			s, err := structuralschema.NewStructural(internal)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			sv, _, err := validation.NewSchemaValidator(internal)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			out[def.Spec.Group+"/"+v.Name+"/"+def.Spec.Names.Kind] = &crd{
				structural: s,
				schema:     sv,
				cel:        cel.NewValidator(s, true, celconfig.PerCallLimit),
			}
		}
	}
	return out
}

// validate returns every reason the API server would reject obj on create.
func (c *crd) validate(obj map[string]any) field.ErrorList {
	defaulting.Default(obj, c.structural)
	var errs field.ErrorList
	opts := structuralschema.UnknownFieldPathOptions{TrackUnknownFieldPaths: true}
	for _, p := range pruning.PruneWithOptions(obj, c.structural, true, opts) {
		errs = append(errs, field.Invalid(field.NewPath(p), nil, "unknown field"))
	}
	errs = append(errs, validation.ValidateCustomResource(nil, obj, c.schema)...)
	celErrs, _ := c.cel.Validate(context.Background(), nil, c.structural, obj, nil, celconfig.RuntimeCELCostBudget)
	return append(errs, celErrs...)
}

// documents returns every YAML document of a file.
func documents(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path) //nolint:gosec // Test fixture paths from the repository.
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // Read-only file.
	var out []map[string]any
	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
	for {
		doc := map[string]any{}
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if len(doc) > 0 {
			out = append(out, doc)
		}
	}
}

func key(obj map[string]any) string {
	apiVersion, _ := obj["apiVersion"].(string)
	kind, _ := obj["kind"].(string)
	return apiVersion + "/" + kind
}

// TestExamples validates every manifest of this provider's API group under
// examples/ against the generated CRDs, and requires an example of each kind.
func TestExamples(t *testing.T) {
	crds := loadCRDs(t)
	seen := map[string]bool{}
	err := filepath.WalkDir(filepath.Join("..", "examples"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return err
		}
		for _, doc := range documents(t, path) {
			if !strings.HasPrefix(key(doc), group+"/") {
				continue
			}
			c, ok := crds[key(doc)]
			if !ok {
				t.Errorf("%s: no CRD for %s", path, key(doc))
				continue
			}
			for _, e := range c.validate(doc) {
				t.Errorf("%s: %s", path, e)
			}
			seen[key(doc)] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range crds {
		if !strings.HasSuffix(k, "/ProviderConfigUsage") && !seen[k] {
			t.Errorf("no example of %s under examples/", k)
		}
	}
}

// TestRequiredParameters proves the CEL rules: a parameter is required when
// the provider may create or update the resource, and not when it only
// observes.
func TestRequiredParameters(t *testing.T) {
	crds := loadCRDs(t)
	cases := map[string]struct {
		manifest string
		wantErr  string
	}{
		"TeamWithoutName": {
			manifest: `{kind: Team, spec: {forProvider: {}}}`,
			wantErr:  "spec.forProvider.name is a required parameter",
		},
		"TeamObservedWithoutName": {
			manifest: `{kind: Team, spec: {managementPolicies: [Observe], forProvider: {}}}`,
		},
		"WebsiteWithoutTeam": {
			manifest: `{kind: Website, spec: {forProvider: {name: Example, domain: example.com}}}`,
			wantErr:  "spec.forProvider.teamId",
		},
		"WebsiteWithTeamRef": {
			manifest: `{kind: Website, spec: {forProvider: {name: Example, domain: example.com, teamIdRef: {name: example}}}}`,
		},
		"WebsiteWithUppercaseDomain": {
			manifest: `{kind: Website, spec: {forProvider: {name: Example, domain: Example.com, teamIdRef: {name: example}}}}`,
			wantErr:  "spec.forProvider.domain in body should match",
		},
		"WebsiteObservedWithoutSpec": {
			manifest: `{kind: Website, spec: {managementPolicies: [Observe], forProvider: {}}}`,
		},
		"UserWithoutPassword": {
			manifest: `{kind: User, spec: {forProvider: {username: customer, role: view-only}}}`,
			wantErr:  "spec.forProvider.passwordSecretRef is a required parameter",
		},
		"UserUpdatedWithoutPassword": {
			manifest: `{kind: User, spec: {managementPolicies: [Observe, Update], forProvider: {username: customer, role: view-only}}}`,
		},
		"UserWithUnknownRole": {
			manifest: `{kind: User, spec: {forProvider: {username: customer, role: owner, passwordSecretRef: {name: s, key: password}}}}`,
			wantErr:  "Unsupported value",
		},
		"TeamUserWithoutRole": {
			manifest: `{kind: TeamUser, spec: {forProvider: {teamId: a, userId: b}}}`,
			wantErr:  "spec.forProvider.role is a required parameter",
		},
		"TeamUserAsOwner": {
			manifest: `{kind: TeamUser, spec: {forProvider: {teamId: a, userId: b, role: team-owner}}}`,
			wantErr:  "Unsupported value",
		},
		"TeamUserObservedWithoutSpec": {
			manifest: `{kind: TeamUser, spec: {managementPolicies: [Observe], forProvider: {}}}`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			obj := map[string]any{}
			if err := yaml.Unmarshal([]byte(tc.manifest), &obj); err != nil {
				t.Fatal(err)
			}
			obj["apiVersion"] = group + "/v1alpha1"
			obj["metadata"] = map[string]any{"name": "example", "namespace": "default"}
			c, ok := crds[key(obj)]
			if !ok {
				t.Fatalf("no CRD for %s", key(obj))
			}
			errs := c.validate(obj)
			if tc.wantErr == "" {
				if len(errs) > 0 {
					t.Fatalf("validation errors = %v, want none", errs)
				}
				return
			}
			if !strings.Contains(errs.ToAggregate().Error(), tc.wantErr) {
				t.Fatalf("validation errors = %v, want one containing %q", errs, tc.wantErr)
			}
		})
	}
}
