package realtime

import "testing"

func TestConfirmationCanSee(t *testing.T) {
	cases := []struct {
		msg  Message
		want bool
	}{
		{Message{Event: "order_created", AssigneeMemberID: "m1"}, true},
		{Message{Event: "order_created", AssigneeMemberID: "m2"}, false},
		{Message{Event: "order_created"}, false},
		{Message{Event: "abandoned_lead_created"}, false},
		{Message{Event: "order_status_synced"}, true},
	}
	for _, c := range cases {
		if got := confirmationCanSee(c.msg, "m1"); got != c.want {
			t.Errorf("%+v: got %v want %v", c.msg, got, c.want)
		}
	}
}
