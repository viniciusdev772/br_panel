package validate

import (
	"strings"
	"testing"
)

func TestParsePublish(t *testing.T) {
	cases := []struct {
		in   string
		opt  PublishOptions
		want string // canonical form, "" when refused
		bad  string // part of the error
	}{
		{"2525:25", PublishOptions{}, "2525:25", ""},
		{"3478:3478/udp", PublishOptions{}, "3478:3478/udp", ""},
		{"3478:3478/UDP", PublishOptions{}, "3478:3478/udp", ""},
		{"127.0.0.1:2525:25/tcp", PublishOptions{}, "2525:25", ""},
		{"0.0.0.0:1883:1883", PublishOptions{Public: true}, "0.0.0.0:1883:1883", ""},
		{"0.0.0.0:1883:1883", PublishOptions{}, "", "ignora o firewall"},
		{"192.0.2.10:1883:1883", PublishOptions{Public: true}, "", "127.0.0.1 ou 0.0.0.0"},
		{"25:25", PublishOptions{}, "", "abaixo de 1024"},
		{"25:25", PublishOptions{Low: true}, "25:25", ""},
		{"22:22", PublishOptions{Low: true}, "", "SSH"},
		{"80:8080", PublishOptions{Low: true}, "", "Nginx"},
		{"443:8080", PublishOptions{Low: true}, "", "Nginx"},
		{"0:25", PublishOptions{}, "", "1 a 65535"},
		{"70000:25", PublishOptions{}, "", "1 a 65535"},
		{"2525", PublishOptions{}, "", "faltou"},
		{"a:b", PublishOptions{}, "", "1 a 65535"},
		{"2525:25/sctp", PublishOptions{}, "", "tcp ou udp"},
		{"1:2:3:4", PublishOptions{}, "", "faltou"},
	}
	for _, c := range cases {
		p, err := ParsePublish(c.in, c.opt)
		if c.want == "" {
			if err == nil || !strings.Contains(err.Error(), c.bad) {
				t.Errorf("%q: erro %v, queria %q", c.in, err, c.bad)
			}
			continue
		}
		if err != nil || p.String() != c.want {
			t.Errorf("%q: %v %v, queria %q", c.in, p, err, c.want)
		}
	}
}

func TestPublishList(t *testing.T) {
	if _, err := PublishList([]string{"2525:25", "2525:26"}, PublishOptions{}); err == nil {
		t.Error("porta repetida aceita")
	}
	if l, err := PublishList([]string{"2525:25", "2525:25/udp", ""}, PublishOptions{}); err != nil || len(l) != 2 {
		t.Errorf("tcp e udp na mesma porta: %v %v", l, err)
	}
	many := make([]string, 0, 17)
	for i := 0; i < 17; i++ {
		many = append(many, strings.Join([]string{"", ""}, "")+itoa(3000+i)+":80")
	}
	if _, err := PublishList(many, PublishOptions{}); err == nil {
		t.Error("17 portas aceitas")
	}
	if got := SplitPublish("2525:25, 3478:3478/udp\n9000:9000"); len(got) != 3 {
		t.Errorf("SplitPublish = %v", got)
	}
}

func TestPublishWith(t *testing.T) {
	if PublishWith(0, "", 5, true) != nil {
		t.Error("sem portas nada a conferir")
	}
	if PublishWith(1, "", 1, false) == nil {
		t.Error("bluegreen aceito")
	}
	if PublishWith(1, "recreate", 2, false) == nil || PublishWith(1, "recreate", 1, true) == nil {
		t.Error("réplicas/autoscale aceitos")
	}
	if PublishWith(1, "recreate", 1, false) != nil {
		t.Error("caso válido recusado")
	}
}

func itoa(n int) string {
	return strings.TrimSpace(strings.Join([]string{string(rune('0' + n/1000%10)), string(rune('0' + n/100%10)), string(rune('0' + n/10%10)), string(rune('0' + n%10))}, ""))
}
