package egress

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

// reach is what an address is, for the three option sets a table row is
// checked against.
type reach int

const (
	// public is reachable with no option at all.
	public reach = iota
	// loopback is reachable with AllowLoopback or AllowPrivate.
	loopback
	// private is reachable with AllowPrivate only.
	private
)

type optionSet struct {
	name                        string
	allowLoopback, allowPrivate bool
}

var optionSets = []optionSet{
	{"default", false, false},
	{"AllowLoopback", true, false},
	{"AllowPrivate", false, true},
	{"both", true, true},
}

func (r reach) want(s optionSet) bool {
	switch r {
	case public:
		return true
	case loopback:
		return s.allowLoopback || s.allowPrivate
	default:
		return s.allowPrivate
	}
}

var privateRanges = []struct {
	addr string
	reach
}{
	{"10.0.0.0", private},
	{"10.1.2.3", private},
	{"10.255.255.255", private},
	{"172.16.0.0", private},
	{"172.20.1.1", private},
	{"172.31.255.255", private},
	{"172.15.255.255", public},
	{"172.32.0.0", public},
	{"192.168.0.0", private},
	{"192.168.1.1", private},
	{"192.168.255.255", private},
	{"100.64.0.0", private},
	{"100.100.100.100", private},
	{"100.100.100.199", private},
	{"100.100.100.201", private},
	{"100.127.255.255", private},
	{"100.63.255.255", public},
	{"100.128.0.0", public},
	{"127.0.0.0", loopback},
	{"127.0.0.1", loopback},
	{"127.255.255.255", loopback},
	{"fc00::1", private},
	{"fd12:3456::1", private},
	{"fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", private},
	{"fd00:ec2::253", private},
	{"fd00:ec2::255", private},
	{"fd20:ce::253", private},
	{"fd20:ce::255", private},
	{"fd00:c1::a9fe:a9fd", private},
	{"fd00:c1::a9fe:a9ff", private},
	{"::1", loopback},
	{"::ffff:10.0.0.1", private},
	{"::ffff:127.0.0.1", loopback},
	{"8.8.8.8", public},
	{"::ffff:8.8.8.8", public},
	{"2606:4700:4700::1111", public},
	{"64:ff9b::808:808", public},
	{"2002:808:808::1", public},
}

// TestAllowPrivatePermitsPrivateRanges checks, address by address, that
// AllowPrivate opens the private ranges and the loopback blocks and nothing
// around them, that AllowLoopback alone still opens loopback only, and that the
// default opens neither.
func TestAllowPrivatePermitsPrivateRanges(t *testing.T) {
	for _, c := range privateRanges {
		addr := netip.MustParseAddr(c.addr)
		for _, s := range optionSets {
			if got, want := admit(addr, s.allowLoopback, s.allowPrivate), c.want(s); got != want {
				t.Errorf("admit(%s) with %s = %v, want %v", c.addr, s.name, got, want)
			}
		}
	}
}

var neverAdmitted = []struct {
	name string
	addr string
}{
	{"link-local v4, cloud metadata", "169.254.169.254"},
	{"link-local v4", "169.254.0.1"},
	{"link-local v6", "fe80::1"},
	{"link-local v6 with a zone", "fe80::1%eth0"},
	{"IPv4-mapped link-local", "::ffff:169.254.169.254"},
	{"NAT64 around the metadata address", "64:ff9b::a9fe:a9fe"},
	{"6to4 around the metadata address", "2002:a9fe:a9fe::1"},
}

// TestAllowPrivateStillRefusesLinkLocal checks that the link-local blocks,
// 169.254.169.254 among them, stay refused under AllowPrivate, alone or with
// AllowLoopback.
func TestAllowPrivateStillRefusesLinkLocal(t *testing.T) {
	for _, c := range neverAdmitted {
		addr := netip.MustParseAddr(c.addr)
		for _, s := range optionSets {
			if admit(addr, s.allowLoopback, s.allowPrivate) {
				t.Errorf("admit(%s) [%s] with %s = true, want false", c.addr, c.name, s.name)
			}
		}
	}
}

// TestAllowPrivateStillRefusesKnownCloudMetadataHosts checks that the
// metadata endpoints that sit inside the opened ranges stay refused under every
// option set, in the mapped form too, while their neighbours in the same range
// are admitted under AllowPrivate: it is the host that is refused, not the
// range.
func TestAllowPrivateStillRefusesKnownCloudMetadataHosts(t *testing.T) {
	cases := []struct {
		vendor, addr string
		neighbours   []string
	}{
		{"Alibaba Cloud", "100.100.100.200", []string{"100.100.100.199", "100.100.100.201"}},
		{"AWS IPv6", "fd00:ec2::254", []string{"fd00:ec2::253", "fd00:ec2::255"}},
		{"GCP IPv6", "fd20:ce::254", []string{"fd20:ce::253", "fd20:ce::255"}},
		{"OCI IPv6", "fd00:c1::a9fe:a9fe", []string{"fd00:c1::a9fe:a9fd", "fd00:c1::a9fe:a9ff"}},
	}
	for _, c := range cases {
		hosts := []string{c.addr}
		if netip.MustParseAddr(c.addr).Is4() {
			hosts = append(hosts, "::ffff:"+c.addr)
		}
		for _, h := range hosts {
			for _, s := range optionSets {
				if admit(netip.MustParseAddr(h), s.allowLoopback, s.allowPrivate) {
					t.Errorf("admit(%s) [%s] with %s = true, want false", h, c.vendor, s.name)
				}
			}
		}
		for _, n := range c.neighbours {
			if !admit(netip.MustParseAddr(n), false, true) {
				t.Errorf("admit(%s) [next to the %s host] with AllowPrivate = false, want true", n, c.vendor)
			}
			if admit(netip.MustParseAddr(n), false, false) {
				t.Errorf("admit(%s) [next to the %s host] by default = true, want false", n, c.vendor)
			}
		}
	}
}

// TestAllowPrivateStillRefusesTheRestOfTheSpecialBlocks checks that every
// special-purpose block AllowPrivate does not name stays refused, including
// the private and loopback addresses written inside NAT64 and 6to4.
func TestAllowPrivateStillRefusesTheRestOfTheSpecialBlocks(t *testing.T) {
	cases := []struct {
		name string
		addr string
	}{
		{"unspecified v4", "0.0.0.0"},
		{"this network", "0.1.2.3"},
		{"unspecified v6", "::"},
		{"multicast v4", "224.0.0.1"},
		{"multicast v6", "ff02::1"},
		{"documentation 192.0.2.0/24", "192.0.2.1"},
		{"documentation 198.51.100.0/24", "198.51.100.1"},
		{"documentation 203.0.113.0/24", "203.0.113.1"},
		{"documentation 2001:db8::/32", "2001:db8::1"},
		{"documentation 3fff::/20", "3fff::1"},
		{"reserved 240.0.0.0/4", "240.0.0.1"},
		{"limited broadcast", "255.255.255.255"},
		{"benchmarking", "198.18.0.1"},
		{"IETF protocol assignments", "192.0.0.1"},
		{"IETF protocol assignments, anycast 192.0.0.9", "192.0.0.9"},
		{"6to4 relay anycast", "192.88.99.1"},
		{"discard-only", "100::1"},
		{"site-local", "fec0::1"},
		{"Teredo", "2001:0:4136:e378:8000:63bf:3fff:fdd2"},
		{"Teredo prefix", "2001::1"},
		{"IETF protocol assignments 2001::/23", "2001:1::1"},
		{"benchmarking 2001:2::/48", "2001:2::1"},
		{"dummy prefix 100:0:0:1::/64", "100:0:0:1::1"},
		{"SRv6 SIDs 5f00::/16", "5f00::1"},
		{"local-use NAT64", "64:ff9b:1::1"},
		{"IPv4-compatible", "::a00:1"},
		{"NAT64 around 10.0.0.1", "64:ff9b::a00:1"},
		{"NAT64 around 127.0.0.1", "64:ff9b::7f00:1"},
		{"6to4 around 10.0.0.1", "2002:a00:1::1"},
		{"6to4 around 127.0.0.1", "2002:7f00:1::1"},
		{"zero address", ""},
	}
	for _, c := range cases {
		addr, _ := netip.ParseAddr(c.addr)
		if c.addr != "" && !addr.IsValid() {
			t.Fatalf("%s: %q does not parse", c.name, c.addr)
		}
		for _, s := range optionSets {
			if admit(addr, s.allowLoopback, s.allowPrivate) {
				t.Errorf("admit(%q) [%s] with %s = true, want false", c.addr, c.name, s.name)
			}
		}
	}
}

// TestAllowPrivateOffByDefault checks that the connection-time judgement of a
// client built without AllowPrivate refuses every private address, and that
// AllowLoopback alone opens loopback addresses and nothing else.
func TestAllowPrivateOffByDefault(t *testing.T) {
	for _, c := range privateRanges {
		if c.reach == public {
			continue
		}
		address := netip.AddrPortFrom(netip.MustParseAddr(c.addr).Unmap(), 443).String()
		for _, s := range optionSets[:2] {
			wantDenied := c.reach != loopback || !s.allowLoopback
			err := judgeFor(Options{AllowLoopback: s.allowLoopback})("tcp", address, nil)
			if denied := errors.Is(err, ErrDestinationDenied); denied != wantDenied {
				t.Errorf("judgeFor(%s) with %s = %v, want denied=%v", address, s.name, err, wantDenied)
			}
		}
	}
}

func getWithin(client *http.Client, url string) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(10*time.Second))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	resp.Body = io.NopCloser(strings.NewReader(string(body)))
	return resp, err
}

// TestAllowPrivateReachesLoopbackThroughNew checks that New hands AllowPrivate
// to the connection-time judgement: a loopback TLS server answers a client
// built with it and is refused to one built without. Other addresses are
// judged through the control hook, which fails an admitted attempt so that no
// connection is made.
func TestAllowPrivateReachesLoopbackThroughNew(t *testing.T) {
	var hits counter
	srv, pool := tlsServer(t, hits.handler(ok))

	resp, err := getWithin(New(Options{AllowPrivate: true, RootCAs: pool}), srv.URL)
	if err != nil {
		t.Fatalf("with AllowPrivate: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Errorf("with AllowPrivate got %d %q, want 200 ok", resp.StatusCode, body)
	}

	if _, err := getWithin(New(Options{RootCAs: pool}), srv.URL); !errors.Is(err, ErrDestinationDenied) {
		t.Errorf("without AllowPrivate: err = %v, want ErrDestinationDenied", err)
	}
	if n := hits.n.Load(); n != 1 {
		t.Errorf("the server saw %d requests, want 1", n)
	}

	admitted := []string{"10.1.2.3", "172.16.5.5", "192.168.1.1", "100.64.0.1", "100.100.100.199", "[fd12:3456::1]", "[fd00:ec2::253]"}
	refused := []string{"169.254.169.254", "[fe80::1]", "[64:ff9b::a00:1]", "[2002:a00:1::1]", "100.100.100.200", "[fd00:ec2::254]", "[fd20:ce::254]", "[fd00:c1::a9fe:a9fe]"}
	fail := map[string]bool{}
	for _, h := range append(append([]string(nil), admitted...), refused...) {
		fail[strings.Trim(h, "[]")] = true
	}
	j := judged{failAfter: fail}
	client := build(Options{AllowPrivate: true}, hooks{control: j.hook})
	for _, host := range admitted {
		_, err := getWithin(client, "https://"+host+":443/")
		if err == nil || errors.Is(err, ErrDestinationDenied) || !strings.Contains(err.Error(), "simulated unreachable host") {
			t.Errorf("%s: err = %v, want the simulated failure that follows admission", host, err)
		}
	}
	for _, host := range refused {
		if _, err := getWithin(client, "https://"+host+":443/"); !errors.Is(err, ErrDestinationDenied) {
			t.Errorf("%s: err = %v, want ErrDestinationDenied", host, err)
		}
	}
	if got, want := len(j.seen()), len(admitted)+len(refused); got != want {
		t.Errorf("judged %d attempts, want %d", got, want)
	}
}
