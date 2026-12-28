// Copyright 2024 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package kubernetes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/validate/content"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/flowcontrol"
)

func TestToDnsName(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{
			name: "underscores to dashes",
			in:   "wp_01he8bebctabr3kgk0qj36d2me_0_services_0",
			want: "wp-01he8bebctabr3kgk0qj36d2me-0-services-0",
		},
		{
			name: "mixed case with dots and dashes",
			in:   "a.0-AA",
			want: "a.0-aa",
		},
		{
			name: "long valid fqdn unchanged",
			in:   "wp-01he8bebctabr3kgk0qj36d2me-0-services-0.woodpecker-runtime.svc.cluster.local",
			want: "wp-01he8bebctabr3kgk0qj36d2me-0-services-0.woodpecker-runtime.svc.cluster.local",
		},
		{
			name: "uppercase with underscores",
			in:   "BUILD_AND_DEPLOY_0",
			want: "build-and-deploy-0",
		},
		{
			name: "spaces to dashes",
			in:   "build and deploy",
			want: "build-and-deploy",
		},
		{
			name: "special char ampersand",
			in:   "build & deploy",
			want: "build-deploy",
		},
		{
			name: "backslash to dash",
			in:   "abc\\def",
			want: "abc-def",
		},
		{
			name: "leading dash trimmed",
			in:   "-build-and-deploy",
			want: "build-and-deploy",
		},
		{
			name: "trailing dash trimmed",
			in:   "test-",
			want: "test",
		},
		{
			name: "leading dot trimmed",
			in:   ".0-a",
			want: "0-a",
		},
		{
			name: "consecutive dots collapsed",
			in:   "ABC..DEF",
			want: "abc.def",
		},
		{
			name: "dot-dash collapsed",
			in:   "0.-a",
			want: "0.a",
		},
		{
			name: "trailing dot trimmed",
			in:   "0-a.",
			want: "0-a",
		},
		{
			name: "consecutive underscores single dash",
			in:   "a__b",
			want: "a-b",
		},
		{
			name: "mixed dots and dashes",
			in:   "a.-.-b",
			want: "a.b",
		},
		{
			name: "unicode emoji replaced",
			in:   "hello🚀world",
			want: "hello-world",
		},
		{
			name: "single valid char",
			in:   "a",
			want: "a",
		},
		{
			name: "numbers only",
			in:   "123",
			want: "123",
		},
		{
			name: "mixed leading trailing",
			in:   "-.-test-.-",
			want: "test",
		},
		{
			name:    "all special chars empty",
			in:      "!!!",
			wantErr: true,
		},
		{
			name:    "all dots empty",
			in:      "...",
			wantErr: true,
		},
		{
			name:    "all dashes empty",
			in:      "---",
			wantErr: true,
		},
		{
			name:    "empty string",
			in:      "",
			wantErr: true,
		},
		{
			name: "truncation needed",
			in:   strings.Repeat("a", 300),
		},
		{
			name: "truncation boundary exact 253",
			in:   strings.Repeat("a", 253),
			want: strings.Repeat("a", 253),
		},
		{
			name: "truncation with trailing dash at cut",
			in:   strings.Repeat("a", 240) + "----" + strings.Repeat("b", 60),
		},
		{
			name: "truncation at dot boundary",
			in:   strings.Repeat("a.", 130),
		},
		{
			name: "truncation with long label segment",
			in:   strings.Repeat("a", 70) + "." + strings.Repeat("b", 70) + "." + strings.Repeat("c", 70),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := toDNSName(tt.in)
			if tt.wantErr {
				assert.ErrorIs(t, err, ErrDNSPatternInvalid)
				return
			}
			assert.NoError(t, err)
			if tt.name == "truncation needed" || tt.name == "truncation with trailing dash at cut" || tt.name == "truncation at dot boundary" || tt.name == "truncation with long label segment" {
				assert.LessOrEqual(t, len(got), validation.DNS1123SubdomainMaxLength)
				assert.Len(t, validation.IsDNS1123Subdomain(got), 0)
				return
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestToDnsNameTruncationUniqueness(t *testing.T) {
	long1 := strings.Repeat("a", 300)
	long2 := strings.Repeat("a", 299) + "b"

	got1, err := toDNSName(long1)
	assert.NoError(t, err)

	got2, err := toDNSName(long2)
	assert.NoError(t, err)

	assert.NotEqual(t, got1, got2, "different long inputs should produce different truncated names")
}

func TestToLabelValue(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{
			name: "underscores preserved",
			in:   "wp_01he8bebctabr3kgk0qj36d2me_0_services_0",
			want: "wp_01he8bebctabr3kgk0qj36d2me_0_services_0",
		},
		{
			name: "dots preserved",
			in:   "a.0-AA",
			want: "a.0-aa",
		},
		{
			name: "uppercase with underscores",
			in:   "BUILD_AND_DEPLOY_0",
			want: "build_and_deploy_0",
		},
		{
			name: "spaces to dashes",
			in:   "build and deploy",
			want: "build-and-deploy",
		},
		{
			name: "special char ampersand",
			in:   "build & deploy",
			want: "build-deploy",
		},
		{
			name: "backslash to dash",
			in:   "abc\\def",
			want: "abc-def",
		},
		{
			name: "leading dash trimmed",
			in:   "-build-and-deploy",
			want: "build-and-deploy",
		},
		{
			name: "trailing dash trimmed",
			in:   "test-",
			want: "test",
		},
		{
			name: "leading dot trimmed",
			in:   ".0-a",
			want: "0-a",
		},
		{
			name: "trailing dot trimmed",
			in:   "0-a.",
			want: "0-a",
		},
		{
			name: "consecutive underscores collapsed",
			in:   "a__b",
			want: "a-b",
		},
		{
			name: "consecutive dots collapsed",
			in:   "ABC..DEF",
			want: "abc-def",
		},
		{
			name: "mixed separators collapsed",
			in:   "a._-b",
			want: "a-b",
		},
		{
			name: "unicode emoji replaced",
			in:   "hello🚀world",
			want: "hello-world",
		},
		{
			name: "single valid char",
			in:   "a",
			want: "a",
		},
		{
			name: "numbers only",
			in:   "123",
			want: "123",
		},
		{
			name: "mixed leading trailing",
			in:   "-.-test-.-",
			want: "test",
		},
		{
			name: "all special chars become empty",
			in:   "!!!",
			want: "",
		},
		{
			name: "empty string is valid",
			in:   "",
			want: "",
		},
		{
			name: "truncation needed",
			in:   strings.Repeat("a", 100),
		},
		{
			name: "truncation boundary exact 63",
			in:   strings.Repeat("a", 63),
			want: strings.Repeat("a", 63),
		},
		{
			name: "truncation with trailing dash at cut",
			in:   strings.Repeat("a", 50) + "----" + strings.Repeat("b", 30),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := toLabelValue(tt.in)
			if tt.wantErr {
				assert.ErrorIs(t, err, ErrLabelInvalid)
				return
			}
			assert.NoError(t, err)
			if tt.name == "truncation needed" || tt.name == "truncation with trailing dash at cut" {
				assert.LessOrEqual(t, len(got), content.LabelValueMaxLength)
				assert.Len(t, content.IsLabelValue(got), 0)
				return
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestToLabelValueTruncationUniqueness(t *testing.T) {
	long1 := strings.Repeat("a", 100)
	long2 := strings.Repeat("a", 99) + "b"

	got1, err := toLabelValue(long1)
	assert.NoError(t, err)

	got2, err := toLabelValue(long2)
	assert.NoError(t, err)

	assert.NotEqual(t, got1, got2, "different long inputs should produce different truncated labels")
}

func TestGetHostnameOrEmpty(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "spaces to dashes",
			in:   "Update repos",
			want: "update-repos",
		},
		{
			name: "underscores to dashes",
			in:   "MY_STEP",
			want: "my-step",
		},
		{
			name: "emoji removed",
			in:   "Build 🚀",
			want: "build",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getHostnameOrEmpty(tt.in)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestApplyClientRateLimit(t *testing.T) {
	t.Parallel()

	t.Run("zero values leave config untouched", func(t *testing.T) {
		cfg := &rest.Config{QPS: 12, Burst: 24}
		applyClientRateLimit(cfg, 0, 0)
		assert.Equal(t, float32(12), cfg.QPS)
		assert.Equal(t, 24, cfg.Burst)

		cfgZeroBurst := &rest.Config{QPS: 12, Burst: 0}
		applyClientRateLimit(cfgZeroBurst, 0, 0)
		assert.Equal(t, float32(12), cfgZeroBurst.QPS)
		assert.Equal(t, 0, cfgZeroBurst.Burst)
	})

	t.Run("positive values overwrite config", func(t *testing.T) {
		cfg := &rest.Config{Host: "https://127.0.0.1:6443"}
		applyClientRateLimit(cfg, 25.5, 50)
		assert.Equal(t, float32(25.5), cfg.QPS)
		assert.Equal(t, 50, cfg.Burst)
		_, err := kubernetes.NewForConfig(cfg)
		require.NoError(t, err)
	})

	t.Run("only qps set defaults burst for client-go", func(t *testing.T) {
		cfg := &rest.Config{Host: "https://127.0.0.1:6443"}
		applyClientRateLimit(cfg, 25, 0)
		assert.Equal(t, float32(25), cfg.QPS)
		assert.Equal(t, rest.DefaultBurst, cfg.Burst)
		_, err := kubernetes.NewForConfig(cfg)
		require.NoError(t, err)
	})

	t.Run("only qps preserves existing positive burst", func(t *testing.T) {
		cfg := &rest.Config{Host: "https://127.0.0.1:6443", Burst: 30}
		applyClientRateLimit(cfg, 25, 0)
		assert.Equal(t, float32(25), cfg.QPS)
		assert.Equal(t, 30, cfg.Burst)
		_, err := kubernetes.NewForConfig(cfg)
		require.NoError(t, err)
	})

	t.Run("only qps leaves burst untouched when custom rate limiter is set", func(t *testing.T) {
		cfg := &rest.Config{
			Host:        "https://127.0.0.1:6443",
			RateLimiter: flowcontrol.NewFakeAlwaysRateLimiter(),
		}
		applyClientRateLimit(cfg, 25, 0)
		assert.Equal(t, float32(25), cfg.QPS)
		assert.Equal(t, 0, cfg.Burst)
		_, err := kubernetes.NewForConfig(cfg)
		require.NoError(t, err)
	})

	t.Run("only burst set leaves qps zero", func(t *testing.T) {
		cfg := &rest.Config{Host: "https://127.0.0.1:6443"}
		applyClientRateLimit(cfg, 0, 20)
		assert.Equal(t, float32(0), cfg.QPS)
		assert.Equal(t, 20, cfg.Burst)
		_, err := kubernetes.NewForConfig(cfg)
		require.NoError(t, err)
	})
}

func TestGetOutOfClusterConfig(t *testing.T) {
	kubeconfig := `apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: test
  context:
    cluster: test
    user: test
current-context: test
users:
- name: test
  user:
    token: test-token
`

	t.Run("from KUBECONFIG", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "kubeconfig")
		require.NoError(t, os.WriteFile(path, []byte(kubeconfig), 0o600))
		t.Setenv("KUBECONFIG", path)

		cfg, err := getOutOfClusterConfig()
		require.NoError(t, err)
		assert.Equal(t, "https://127.0.0.1:6443", cfg.Host)
		assert.Equal(t, float32(0), cfg.QPS)
		assert.Equal(t, 0, cfg.Burst)
	})

	t.Run("from HOME default path", func(t *testing.T) {
		home := t.TempDir()
		kubeDir := filepath.Join(home, ".kube")
		require.NoError(t, os.MkdirAll(kubeDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(kubeDir, "config"), []byte(kubeconfig), 0o600))
		t.Setenv("KUBECONFIG", "")
		t.Setenv("HOME", home)

		cfg, err := getOutOfClusterConfig()
		require.NoError(t, err)
		assert.Equal(t, "https://127.0.0.1:6443", cfg.Host)
	})

	t.Run("missing file returns error", func(t *testing.T) {
		t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "does-not-exist"))

		cfg, err := getOutOfClusterConfig()
		require.Error(t, err)
		assert.Nil(t, cfg)
	})
}
