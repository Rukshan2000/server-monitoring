package agent

import (
	"strings"
	"testing"
	"time"
)

func TestParseLogins(t *testing.T) {
	journal := `{"MESSAGE":"Accepted publickey for root from 203.0.113.5 port 5022 ssh2: ED25519 SHA256:abc","__REALTIME_TIMESTAMP":"2000000"}
{"MESSAGE":"Failed password for root from 203.0.113.9 port 1 ssh2","__REALTIME_TIMESTAMP":"3000000"}
{"MESSAGE":"Accepted password for deploy from 2001:db8::1 port 22 ssh2","__REALTIME_TIMESTAMP":"4000000"}
{"MESSAGE":[1,2],"__REALTIME_TIMESTAMP":"5000000"}`
	got := parseLogins(strings.NewReader(journal), time.UnixMicro(1000000))
	if len(got) != 2 || got[0].User != "root" || got[0].Key != "SHA256:abc" || got[1].IP != "2001:db8::1" || got[1].Method != "password" {
		t.Fatalf("%+v", got)
	}
	if again := parseLogins(strings.NewReader(journal), got[1].At); len(again) != 0 {
		t.Fatal("reported twice", again)
	}
}
