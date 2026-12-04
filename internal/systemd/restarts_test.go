package systemd

import "testing"

func TestParseRestarts(t *testing.T) {
	got := ParseRestarts("Id=brpanel-web.service\nNRestarts=3\n\nId=brpanelr1-web.service\nNRestarts=0\n\nId=ghost.service\n\nNRestarts=zz\n")
	if len(got) != 2 || got["brpanel-web.service"] != 3 || got["brpanelr1-web.service"] != 0 {
		t.Errorf("%v", got)
	}
	if len(ParseRestarts("")) != 0 || Restarts(nil) != nil {
		t.Error("vazio")
	}
}
