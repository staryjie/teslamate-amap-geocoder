package watcher

import "testing"

func TestParseCarID(t *testing.T) {
	cases := []struct {
		topic string
		id    int64
		ok    bool
	}{
		{"teslamate/cars/1/state", 1, true},
		{"teslamate/cars/42/state", 42, true},
		{"teslamate/cars/abc/state", 0, false},
		{"teslamate/state", 0, false},
	}
	for _, c := range cases {
		id, ok := parseCarID(c.topic)
		if id != c.id || ok != c.ok {
			t.Fatalf("parseCarID(%q) = %d,%v want %d,%v", c.topic, id, ok, c.id, c.ok)
		}
	}
}

func TestParseState(t *testing.T) {
	cases := []struct {
		payload string
		want    string
	}{
		{"driving", "driving"},
		{"  online \n", "online"},
		{`{"state":"charging"}`, "charging"},
		{`{"car_id":1}`, ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := parseState([]byte(c.payload)); got != c.want {
			t.Fatalf("parseState(%q) = %q want %q", c.payload, got, c.want)
		}
	}
}
