package nsconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
		{Exclusion{"Deployment", "payments"}, "Job", "payments", false},           // kind must match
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
