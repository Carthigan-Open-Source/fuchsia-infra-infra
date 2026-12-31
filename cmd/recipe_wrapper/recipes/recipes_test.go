// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package recipes

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestResolveBuildProperties(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		isLed               bool
		inputProperties     map[string]any
		versionedProperties map[string]any
		expectProperties    map[string]any
		expectErr           bool
	}{
		{
			name:            "passes through versioned properties",
			inputProperties: map[string]any{},
			versionedProperties: map[string]any{
				"foo": "bar",
			},
			expectProperties: map[string]any{
				"foo": "bar",
			},
		},
		{
			name: "request properties override versioned properties",
			inputProperties: map[string]any{
				"foo": "request_value",
			},
			versionedProperties: map[string]any{
				"foo": "versioned_value",
				"bar": "baz",
			},
			expectProperties: map[string]any{
				"foo": "request_value",
				"bar": "baz",
			},
		},
		{
			// "recipe" is a special case, and the only property for which the
			// versioned value should always override the value in the build
			// input.
			name: "versioned recipe property overrides request property",
			inputProperties: map[string]any{
				"foo":    "request_foo",
				"recipe": "request_recipe",
			},
			versionedProperties: map[string]any{
				"foo":    "versioned_foo",
				"bar":    "versioned_bar",
				"recipe": "versioned_recipe",
			},
			expectProperties: map[string]any{
				"foo":    "request_foo",
				"bar":    "versioned_bar",
				"recipe": "versioned_recipe",
			},
		},
		{
			// On the off chance that the versioned properties don't specify a
			// recipe, we should respect the recipe from the build input.
			name: "request recipe used if no versioned property",
			inputProperties: map[string]any{
				"recipe": "request_recipe",
			},
			versionedProperties: map[string]any{},
			expectProperties: map[string]any{
				"recipe": "request_recipe",
			},
		},
		{
			// Make sure it overwrites rather than concatenating list values.
			name: "overwrites list props",
			inputProperties: map[string]any{
				"list_prop": []any{"foo"},
			},
			versionedProperties: map[string]any{
				"list_prop": []any{"bar"},
			},
			expectProperties: map[string]any{
				"list_prop": []any{"foo"},
			},
		},
		{
			name:  "prioritizes led edits",
			isLed: true,
			inputProperties: map[string]any{
				ledEditedPropertiesProp: map[string]any{
					"added":  "x",
					"edited": "y",
					// Even the "recipe" property value from the led edits
					// should be prioritized.
					recipeProperty: "recipe_name",
				},
				ledRemovedPropertiesProp: []any{"deleted"},
			},
			versionedProperties: map[string]any{
				"deleted":      "deleted_value",
				"edited":       "edited_value_value",
				recipeProperty: "old_recipe",
			},
			expectProperties: map[string]any{
				"added":        "x",
				"edited":       "y",
				recipeProperty: "recipe_name",
			},
		},
		{
			name: "ignores led edits on non-led builds",
			inputProperties: map[string]any{
				"$recipe_engine/led": map[string]any{
					"shadowed_bucket": "ci",
				},
				ledEditedPropertiesProp: map[string]any{
					"added":        "x",
					"edited":       "y",
					recipeProperty: "recipe_name",
				},
				ledRemovedPropertiesProp: []any{"deleted"},
			},
			versionedProperties: map[string]any{
				"deleted":      "deleted_value",
				"edited":       "edited_value",
				recipeProperty: "old_recipe",
			},
			expectProperties: map[string]any{
				"$recipe_engine/led": map[string]any{
					"shadowed_bucket": "ci",
				},
				"deleted":      "deleted_value",
				"edited":       "edited_value",
				recipeProperty: "old_recipe",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			builder := &buildbucketpb.BuilderID{
				Project: "fuchsia", Bucket: "ci", Builder: "bldr",
			}
			build := &buildbucketpb.Build{
				Builder: builder,
				Input:   &buildbucketpb.Build_Input{},
			}
			if test.isLed {
				builder.Bucket = "ci.shadow"
				build.Infra = &buildbucketpb.BuildInfra{
					Led: &buildbucketpb.BuildInfra_Led{
						ShadowedBucket: "ci",
					},
				}
			}
			var err error
			build.Input.Properties, err = structpb.NewStruct(test.inputProperties)
			if err != nil {
				t.Fatal(err)
			}
			integrationDir := t.TempDir()
			propertiesPath := filepath.Join(
				integrationDir,
				propertiesFileForBuilder(builder))
			jsonProps, err := json.Marshal(test.versionedProperties)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, propertiesPath, []byte(jsonProps))

			if err := resolveBuildProperties(ctx, integrationDir, build); err != nil {
				if !test.expectErr {
					t.Fatalf("got unexpected error: %s", err)
				}
				return
			} else if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
			if diff := cmp.Diff(test.expectProperties, build.Input.Properties.AsMap()); diff != "" {
				t.Errorf("resolveBuildProperties(): output differs (-want, +got):\n%s", diff)
			}
		})
	}
}

func TestReadVersionedProperties(t *testing.T) {
	builder := &buildbucketpb.BuilderID{
		Project: "fuchsia", Bucket: "ci", Builder: "bldr",
	}

	props := map[string]any{
		"nested_map": map[string]any{
			"server": "url",
		},
		"number": float64(1234),
		"bool":   true,
	}

	integrationDir := t.TempDir()

	writeFile(
		t,
		filepath.Join(integrationDir, propertiesFileForBuilder(builder)),
		mustMarshalJSON(t, props))

	got, err := versionedProperties(context.Background(), integrationDir, builder)
	if err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff(props, got.AsMap()); diff != "" {
		t.Errorf("readVersionedProperties() output differs (-want, +got):\n%s", diff)
	}

	// Shadow builders should use same properties file as non-shadow counterparts.
	shadowBuilder := &buildbucketpb.BuilderID{
		Project: "fuchsia", Bucket: "ci.shadow", Builder: "bldr",
	}
	got, err = versionedProperties(context.Background(), integrationDir, shadowBuilder)
	if err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff(props, got.AsMap()); diff != "" {
		t.Errorf("readVersionedProperties() output differs (-want, +got):\n%s", diff)
	}
}

func TestDownloadRecipesCASBundleValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		isLed           bool
		inputProperties map[string]any
		wantErrSubstr   string
	}{
		{
			name: "non-led build with cas recipe bundle",
			inputProperties: map[string]any{
				ledCASRecipeBundleProp: map[string]any{
					"cas_instance": "projects/example/instances/default_instance",
					"digest": map[string]any{
						"hash":       "abc123",
						"size_bytes": 42,
					},
				},
			},
			wantErrSubstr: "only allowed on led builds",
		},
		{
			name: "non-led build with shadowed_bucket input property",
			inputProperties: map[string]any{
				"$recipe_engine/led": map[string]any{
					"shadowed_bucket": "ci",
				},
				ledCASRecipeBundleProp: map[string]any{
					"cas_instance": "projects/example/instances/default_instance",
					"digest": map[string]any{
						"hash":       "abc123",
						"size_bytes": 42,
					},
				},
			},
			wantErrSubstr: "only allowed on led builds",
		},
		{
			name: "non-led build with digest only",
			inputProperties: map[string]any{
				ledCASRecipeBundleProp: map[string]any{
					"digest": map[string]any{
						"hash":       "abc123",
						"size_bytes": 42,
					},
				},
			},
			wantErrSubstr: "only allowed on led builds",
		},
		{
			name:  "led build missing digest",
			isLed: true,
			inputProperties: map[string]any{
				ledCASRecipeBundleProp: map[string]any{
					"cas_instance": "projects/example/instances/default_instance",
				},
			},
			wantErrSubstr: "both cas_instance and digest must be set",
		},
		{
			name:  "led build missing cas_instance",
			isLed: true,
			inputProperties: map[string]any{
				ledCASRecipeBundleProp: map[string]any{
					"digest": map[string]any{
						"hash":       "abc123",
						"size_bytes": 42,
					},
				},
			},
			wantErrSubstr: "both cas_instance and digest must be set",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			propsStruct, err := structpb.NewStruct(test.inputProperties)
			if err != nil {
				t.Fatal(err)
			}
			builder := &buildbucketpb.BuilderID{
				Project: "fuchsia", Bucket: "ci", Builder: "bldr",
			}
			build := &buildbucketpb.Build{
				Builder: builder,
				Input: &buildbucketpb.Build_Input{
					Properties: propsStruct,
				},
			}
			if test.isLed {
				builder.Bucket = "ci.shadow"
				build.Infra = &buildbucketpb.BuildInfra{
					Led: &buildbucketpb.BuildInfra_Led{
						ShadowedBucket: "ci",
					},
				}
			}
			_, err = downloadRecipes(context.Background(), build, t.TempDir(), t.TempDir())
			if err == nil {
				t.Fatalf("downloadRecipes() returned nil error, want error")
			}
			if !strings.Contains(err.Error(), test.wantErrSubstr) {
				t.Errorf("downloadRecipes() error = %q, want substring %q", err.Error(), test.wantErrSubstr)
			}
		})
	}
}

func TestAllowsGerritRecipeChange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		bucket string
		isLed  bool
		want   bool
	}{
		{name: "try bucket", bucket: "try", want: true},
		{name: "global.try bucket", bucket: "global.try", want: true},
		{name: "global.dev.try bucket", bucket: "global.dev.try", want: true},
		{name: "custom.try bucket", bucket: "custom.try", want: true},
		{name: "manual bucket", bucket: "manual", want: true},
		{name: "global.manual bucket", bucket: "global.manual", want: true},
		{name: "global.dev.manual bucket", bucket: "global.dev.manual", want: true},
		{name: "custom.manual bucket", bucket: "custom.manual", want: true},
		{name: "led shadow of ci", bucket: "ci.shadow", isLed: true, want: true},
		{name: "led shadow of custom.manual.owners", bucket: "custom.manual.owners.shadow", isLed: true, want: true},
		{name: "custom.manual.owners bucket", bucket: "custom.manual.owners", want: false},
		{name: "cron bucket", bucket: "cron", want: false},
		{name: "custom.cron bucket", bucket: "custom.cron", want: false},
		{name: "ci bucket", bucket: "ci", want: false},
		{name: "global.ci bucket", bucket: "global.ci", want: false},
		{name: "prod bucket", bucket: "prod", want: false},
		{name: "global.roller bucket", bucket: "global.roller", want: false},
		{name: "non-led shadow bucket name", bucket: "ci.shadow", isLed: false, want: false},
		{name: "empty bucket", bucket: "", want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			build := &buildbucketpb.Build{
				Builder: &buildbucketpb.BuilderID{
					Project: "fuchsia",
					Bucket:  test.bucket,
					Builder: "bldr",
				},
			}
			if test.isLed {
				build.Infra = &buildbucketpb.BuildInfra{
					Led: &buildbucketpb.BuildInfra_Led{
						ShadowedBucket: strings.TrimSuffix(test.bucket, ".shadow"),
					},
				}
			}
			if got := allowsGerritRecipeChange(build); got != test.want {
				t.Errorf("allowsGerritRecipeChange(bucket=%q, isLed=%v) = %v, want %v", test.bucket, test.isLed, got, test.want)
			}
		})
	}
}

func TestDownloadRecipesRejectsGerritRecipeChangeOnNonTryBuckets(t *testing.T) {
	t.Parallel()

	for _, bucket := range []string{"custom.manual.owners", "cron", "ci", "global.ci", "prod"} {
		t.Run(bucket, func(t *testing.T) {
			build := &buildbucketpb.Build{
				Builder: &buildbucketpb.BuilderID{
					Project: "fuchsia",
					Bucket:  bucket,
					Builder: "bldr",
				},
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
					GerritChanges: []*buildbucketpb.GerritChange{
						{
							Host:     "fuchsia-review.googlesource.com",
							Project:  "infra/recipes",
							Change:   123456,
							Patchset: 1,
						},
					},
				},
			}
			_, err := downloadRecipes(context.Background(), build, t.TempDir(), t.TempDir())
			if err == nil {
				t.Fatalf("downloadRecipes() returned nil error for bucket %q, want error", bucket)
			}
			want := "gerrit recipe change is only allowed on try/manual or led builds"
			if !strings.Contains(err.Error(), want) {
				t.Errorf("downloadRecipes() error = %q, want substring %q", err.Error(), want)
			}
		})
	}
}

func writeFile(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustMarshalJSON(t *testing.T, obj any) []byte {
	res, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return res
}
