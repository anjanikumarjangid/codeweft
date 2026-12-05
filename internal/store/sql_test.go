package store

import "testing"

func TestAccessByName(t *testing.T) {
	for m, want := range map[string]string{
		"findByCustomerId": AccessRead, "saveAll": AccessWrite, "deleteBySubscriptionIds": AccessWrite,
		"criteriaSearch": AccessRead, "bulkUpdate": AccessWrite, "archive": "",
	} {
		if got := accessByName(m); got != want {
			t.Errorf("accessByName(%q) = %q, want %q", m, got, want)
		}
	}
}
