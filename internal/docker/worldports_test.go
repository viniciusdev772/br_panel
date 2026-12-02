package docker

import "testing"

func TestWorldPorts(t *testing.T) {
	list := []ContainerSummary{
		{Names: []string{"/brp-a-r1-0"}, State: "running", Labels: map[string]string{"brpanel.app": "a"}, Ports: []PortSummary{
			{IP: "127.0.0.1", PrivatePort: 80, PublicPort: 3100, Type: "tcp"},
			{IP: "0.0.0.0", PrivatePort: 3478, PublicPort: 3478, Type: "udp"},
			{IP: "::", PrivatePort: 3478, PublicPort: 3478, Type: "udp"},
			{PrivatePort: 9999, Type: "tcp"}, // exposed, not published
		}},
		{Names: []string{"/outro"}, State: "running", Ports: []PortSummary{{IP: "::", PrivatePort: 22, PublicPort: 2222, Type: "tcp"}}},
		{Names: []string{"/parado"}, State: "exited", Ports: []PortSummary{{IP: "0.0.0.0", PrivatePort: 1, PublicPort: 1111, Type: "tcp"}}},
	}
	got := WorldPorts(list)
	if len(got) != 2 || got[0].Port != 2222 || got[0].App != "" || got[1].Port != 3478 || got[1].App != "a" || got[1].Proto != "udp" {
		t.Fatalf("WorldPorts = %+v", got)
	}
}
