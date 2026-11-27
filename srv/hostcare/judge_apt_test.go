package hostcare

import "testing"

func TestJudgeAptFailureKeepsFirstSightings(t *testing.T) {
	now := int64(2_000_000)
	st := &State{m: map[string]string{"sec.openssl": "1000"}}
	fs, _ := Judge(Facts{At: now, Apt: AptFacts{At: now, Err: "apt-get failed"}}, Settings{}, st)
	if st.num("sec.openssl") != 1000 {
		t.Errorf("first sighting lost: %v", st.keys("sec."))
	}
	for _, f := range fs {
		if f.ID == "updates.security" && f.State == "ok" {
			t.Errorf("failed check reported ok: %+v", f)
		}
	}
}
