package egress

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

// TestPermittedByFollowsTheConnectionJudgement checks that PermittedBy reaches
// the conclusion the connection-time judgement of a client built with the same
// options reaches, for every combination of the two switches.
func TestPermittedByFollowsTheConnectionJudgement(t *testing.T) {
	cases := []struct {
		addr string
		reach
		// never marks an address no option set opens.
		never bool
	}{
		{addr: "8.8.8.8", reach: public},
		{addr: "2606:4700:4700::1111", reach: public},
		{addr: "10.1.2.3", reach: private},
		{addr: "172.16.5.5", reach: private},
		{addr: "127.0.0.1", reach: loopback},
		{addr: "::1", reach: loopback},
		{addr: "169.254.169.254", never: true},
		{addr: "::ffff:10.0.0.1", reach: private},
		{addr: "100.100.100.200", never: true},
		{addr: "fd00:ec2::254", never: true},
	}
	fail := map[string]bool{}
	for _, c := range cases {
		addr := netip.MustParseAddr(c.addr)
		fail[addr.String()] = true
		fail[addr.Unmap().String()] = true
	}

	for _, s := range optionSets {
		o := Options{AllowLoopback: s.allowLoopback, AllowPrivate: s.allowPrivate}
		if PermittedBy(netip.Addr{}, o) {
			t.Errorf("PermittedBy(zero Addr) with %s = true, want false", s.name)
		}
		j := judged{failAfter: fail}
		client := build(o, hooks{control: j.hook})
		for _, c := range cases {
			addr := netip.MustParseAddr(c.addr)
			want := !c.never && c.want(s)
			got := PermittedBy(addr, o)
			if got != want {
				t.Errorf("PermittedBy(%s) with %s = %v, want %v", c.addr, s.name, got, want)
			}

			_, err := getWithin(client, "https://"+netip.AddrPortFrom(addr, 443).String()+"/")
			denied := errors.Is(err, ErrDestinationDenied)
			admitted := err != nil && !denied && strings.Contains(err.Error(), "simulated unreachable host")
			if got && !admitted {
				t.Errorf("%s with %s: PermittedBy is true but the client answered %v", c.addr, s.name, err)
			}
			if !got && !denied {
				t.Errorf("%s with %s: PermittedBy is false but the client answered %v", c.addr, s.name, err)
			}
		}
		if n := len(j.seen()); n != len(cases) {
			t.Errorf("with %s the connection-time judgement saw %d attempts, want %d", s.name, n, len(cases))
		}
	}
}

// TestPermittedByRefusesMetadataHosts checks that every listed cloud metadata
// host is refused under every option set, in the mapped form too, while the
// addresses next to it are permitted under AllowPrivate.
func TestPermittedByRefusesMetadataHosts(t *testing.T) {
	if len(cloudMetadataHosts) == 0 {
		t.Fatal("the metadata host table is empty, so there is nothing to check")
	}
	for _, p := range cloudMetadataHosts {
		host := p.Addr()
		forms := []netip.Addr{host}
		if host.Is4() {
			forms = append(forms, netip.AddrFrom16(host.As16()))
		}
		for _, h := range forms {
			for _, s := range optionSets {
				if PermittedBy(h, Options{AllowLoopback: s.allowLoopback, AllowPrivate: s.allowPrivate}) {
					t.Errorf("PermittedBy(%s) with %s = true, want false", h, s.name)
				}
			}
		}
		for _, n := range []netip.Addr{host.Prev(), host.Next()} {
			if !PermittedBy(n, Options{AllowPrivate: true}) {
				t.Errorf("PermittedBy(%s) [next to %s] with AllowPrivate = false, want true", n, host)
			}
			if PermittedBy(n, Options{}) {
				t.Errorf("PermittedBy(%s) [next to %s] by default = true, want false", n, host)
			}
		}
	}
}
