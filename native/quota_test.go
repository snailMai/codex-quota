package main

import "testing"

func TestParseQuotaDescription(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       quotas
	}{
		{"both windows", "5-hour usage: 21% left. Weekly usage: 56% left", quotas{quotaWindow{21, true}, quotaWindow{56, true}}},
		{"zero and full", "5-hour usage: 0% left. Weekly usage: 100% left", quotas{quotaWindow{0, true}, quotaWindow{100, true}}},
		{"weekly only", "Weekly usage: 56% left", quotas{Weekly: quotaWindow{56, true}}},
		{"other button", "Using credits", quotas{}},
		{"bad percent", "5-hour usage: 101% left. Weekly usage: 56% left", quotas{Weekly: quotaWindow{56, true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseQuotaDescription(tc.text); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
