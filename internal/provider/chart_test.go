package provider

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"helm.sh/helm/v3/pkg/releaseutil"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

const chartDir = "../../charts/provider-percona-server-mysql"

// renderChart renders the chart's own templates with values over its
// default values, as `helm template` would, and returns the objects by kind.
// Lists in values replace the default lists, as in `helm --values`.
func renderChart(t *testing.T, values map[string]any) (map[string][]map[string]any, error) {
	t.Helper()

	chrt, err := loader.Load(chartDir)
	require.NoError(t, err)
	vals, err := chartutil.ToRenderValues(chrt, values, chartutil.ReleaseOptions{
		Name:      "test",
		Namespace: "default",
		IsInstall: true,
	}, chartutil.DefaultCapabilities)
	require.NoError(t, err)
	files, err := engine.Render(chrt, vals)
	if err != nil {
		return nil, err
	}

	objects := map[string][]map[string]any{}
	for name, content := range files {
		if !strings.HasPrefix(name, chrt.Name()+"/templates/") || !strings.HasSuffix(name, ".yaml") {
			continue
		}
		for _, doc := range releaseutil.SplitManifests(content) {
			obj := map[string]any{}
			require.NoError(t, yaml.Unmarshal([]byte(doc), &obj), name)
			if kind, ok := obj["kind"].(string); ok {
				objects[kind] = append(objects[kind], obj)
			}
		}
	}
	return objects, nil
}

// defaultPresets returns the defaultPreset the rendered Provider names for
// each topology that has one.
func defaultPresets(t *testing.T, objects map[string][]map[string]any) map[string]string {
	t.Helper()

	require.Len(t, objects["Provider"], 1)
	topologies, ok := lookup(objects["Provider"][0], []string{"spec", "topologies"})
	require.True(t, ok, "the Provider has topologies")
	out := map[string]string{}
	for name, topology := range topologies.(map[string]any) {
		if preset, ok := lookup(topology.(map[string]any), []string{"defaultPreset"}); ok {
			out[name] = preset.(string)
		}
	}
	return out
}

// chartPresets returns the presets list of the chart's values.yaml.
func chartPresets(t *testing.T) []any {
	t.Helper()

	chrt, err := loader.Load(chartDir)
	require.NoError(t, err)
	presets, ok := chrt.Values["presets"].([]any)
	require.True(t, ok, "values.yaml has a presets list")
	return presets
}

func TestChartDefaultPreset(t *testing.T) {
	t.Parallel()

	t.Run("names the default preset of each topology", func(t *testing.T) {
		t.Parallel()

		objects, err := renderChart(t, nil)
		require.NoError(t, err)

		presetTopology := map[string]any{}
		for _, preset := range objects["ClusterInstancePreset"] {
			name, _ := lookup(preset, []string{"metadata", "name"})
			topology, _ := lookup(preset, []string{"spec", "topology", "type"})
			presetTopology[name.(string)] = topology
		}

		got := defaultPresets(t, objects)
		assert.Equal(t, map[string]string{
			common.TopologyAsync:            "ps-async-small",
			common.TopologyGroupReplication: "ps-groupreplication-small",
		}, got)
		for topology, preset := range got {
			assert.Equal(t, topology, presetTopology[preset], "%s names a rendered ClusterInstancePreset of its topology", topology)
		}
	})

	t.Run("moving default: true moves the default preset", func(t *testing.T) {
		t.Parallel()

		presets := []any{}
		for _, p := range chartPresets(t) {
			preset := p.(map[string]any)
			if preset["name"] == "groupreplication-small" {
				preset["default"] = false
			}
			presets = append(presets, preset)
		}
		presets = append(presets, map[string]any{
			"name":    "groupreplication-dev",
			"enabled": true,
			"default": true,
			"spec": map[string]any{
				"providerRef": map[string]any{"name": common.ProviderName},
				"topology":    map[string]any{"type": common.TopologyGroupReplication},
			},
		})

		objects, err := renderChart(t, map[string]any{"presets": presets})
		require.NoError(t, err)

		assert.Equal(t, map[string]string{
			common.TopologyAsync:            "ps-async-small",
			common.TopologyGroupReplication: "ps-groupreplication-dev",
		}, defaultPresets(t, objects))
	})

	t.Run("a topology without a default preset has none", func(t *testing.T) {
		t.Parallel()

		presets := []any{}
		for _, p := range chartPresets(t) {
			preset := p.(map[string]any)
			if preset["name"] == "async-small" {
				preset["enabled"] = false
			}
			presets = append(presets, preset)
		}

		objects, err := renderChart(t, map[string]any{"presets": presets})
		require.NoError(t, err)

		assert.Equal(t, map[string]string{
			common.TopologyGroupReplication: "ps-groupreplication-small",
		}, defaultPresets(t, objects))
	})

	for name, tc := range map[string]struct {
		preset  map[string]any
		wantErr string
	}{
		"a second default for a topology": {
			preset: map[string]any{
				"name": "groupreplication-dev", "enabled": true, "default": true,
				"spec": map[string]any{"topology": map[string]any{"type": common.TopologyGroupReplication}},
			},
			wantErr: `presets groupreplication-small and groupreplication-dev are both the default for topology "groupreplication"`,
		},
		"a default without a topology": {
			preset:  map[string]any{"name": "dev", "enabled": true, "default": true, "spec": map[string]any{}},
			wantErr: "preset dev is a default preset but sets no spec.topology.type",
		},
		"a default for a topology the provider does not have": {
			preset: map[string]any{
				"name": "sharded-small", "enabled": true, "default": true,
				"spec": map[string]any{"topology": map[string]any{"type": "sharded"}},
			},
			wantErr: `default preset ps-sharded-small names topology "sharded", which the provider does not have`,
		},
	} {
		t.Run("fails on "+name, func(t *testing.T) {
			t.Parallel()

			_, err := renderChart(t, map[string]any{"presets": append(chartPresets(t), tc.preset)})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}
