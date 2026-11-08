package nsconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestParseExclusions(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []Exclusion
		wantErr bool
	}{
		{name: "empty", raw: "", want: nil},
		{name: "single", raw: "Deployment/payments", want: []Exclusion{{Kind: "Deployment", Pattern: "payments"}}},
		{
			name: "multiple with spaces",
			raw:  "Deployment/payments , Job/nightly-*",
			want: []Exclusion{
				{Kind: "Deployment", Pattern: "payments"},
				{Kind: "Job", Pattern: "nightly-*"},
			},
		},
		{name: "glob prefix", raw: "Job/nightly-*", want: []Exclusion{{Kind: "Job", Pattern: "nightly-*"}}},
		{name: "unknown kind", raw: "ReplicaSet/foo", wantErr: true},
		{name: "missing name", raw: "Deployment/", wantErr: true},
		{name: "missing kind", raw: "/payments", wantErr: true},
		{name: "bare star", raw: "Deployment/*", want: []Exclusion{{Kind: "Deployment", Pattern: "*"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseExclusions(tc.raw)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestExclusionMatches(t *testing.T) {
	cases := []struct {
		exc   Exclusion
		kind  string
		name  string
		match bool
	}{
		{Exclusion{"Deployment", "payments"}, "Deployment", "payments", true},
		{Exclusion{"Deployment", "payments"}, "Deployment", "payments-api", false},
		{Exclusion{"Deployment", "payments"}, "Job", "payments", false}, // kind must match
		{Exclusion{"Job", "nightly-*"}, "Job", "nightly-2026-11-08", true},
		{Exclusion{"Job", "nightly-*"}, "Job", "weekly-nightly-1", false},
		{Exclusion{"Deployment", "*"}, "Deployment", "anything", true},
		{Exclusion{"Pod", "debug-shell"}, "Pod", "debug-shell", true},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.match, tc.exc.Matches(tc.kind, tc.name),
			"%s/%s vs %s/%s", tc.exc.Kind, tc.exc.Pattern, tc.kind, tc.name)
	}
}

func TestParseMountPaths(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []MountPath
		wantErr bool
	}{
		{name: "empty", raw: "", want: nil},
		{
			name: "dir + file",
			raw:  `[{"mountPath":"/etc/ssl/certs/"},{"mountPath":"/opt/app/ca.pem","subPath":"ca-certificates.crt"}]`,
			want: []MountPath{
				{MountPath: "/etc/ssl/certs/"},
				{MountPath: "/opt/app/ca.pem", SubPath: "ca-certificates.crt"},
			},
		},
		{name: "invalid json", raw: "{nope", wantErr: true},
		{name: "missing mountPath", raw: `[{"subPath":"x"}]`, wantErr: true},
		{name: "empty array", raw: `[]`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMountPaths(tc.raw)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSettingsFrom(t *testing.T) {
	t.Run("enabled with valid annotations", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   "prod",
			Labels: map[string]string{LabelEnabled: LabelValueEnabled},
			Annotations: map[string]string{
				AnnotExclusions: "Deployment/payments,Job bad entry missing slash",
				AnnotMountPaths: "[{\"mountPath\":\"/ca/\"}]",
			},
		}}
		s := SettingsFrom(ns)
		assert.True(t, s.Enabled)
		assert.Equal(t, []Exclusion{{Kind: "Deployment", Pattern: "payments"}}, s.Exclusions) // invalid entry dropped
		assert.Equal(t, []MountPath{{MountPath: "/ca/"}}, s.MountPaths)
		assert.NotEmpty(t, s.Warnings) // the invalid exclusion entry warned
	})

	t.Run("disabled namespace", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}}
		s := SettingsFrom(ns)
		assert.False(t, s.Enabled)
		assert.Empty(t, s.Exclusions)
	})

	t.Run("malformed mount json is fail-open", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:        "prod",
			Labels:      map[string]string{LabelEnabled: LabelValueEnabled},
			Annotations: map[string]string{AnnotMountPaths: "{nope"},
		}}
		s := SettingsFrom(ns)
		assert.True(t, s.Enabled)
		assert.Nil(t, s.MountPaths) // defaults will be used
		assert.NotEmpty(t, s.Warnings)
	})
}
