package egress

import "net/netip"

// specialV4 holds the IPv4 blocks that are not public unicast. The blocks are
// those the IANA IPv4 Special-Purpose Address Registry marks not globally
// reachable, plus multicast.
var specialV4 = prefixes(
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.0.0.0/24",
	"192.0.2.0/24",
	"192.88.99.0/24",
	"192.168.0.0/16",
	"198.18.0.0/15",
	"198.51.100.0/24",
	"203.0.113.0/24",
	"224.0.0.0/4",
	"240.0.0.0/4",
)

// specialV6 holds the IPv6 blocks that are not public unicast and that
// [Permitted] does not already refuse; entries redundant with the 2000::/3
// requirement are listed anyway so the table reads as the registry does.
var specialV6 = prefixes(
	"::/128",
	"::1/128",
	"100::/64",
	"2001::/23",
	"2001:2::/48",
	"2001:db8::/32",
	"3fff::/20",
	"fc00::/7",
	"fe80::/10",
	"ff00::/8",
)

// privateBlocks holds the blocks [Options].AllowPrivate opens beyond public
// unicast: the private ranges, the shared address space of carrier-grade NAT,
// and loopback. Every other block of specialV4 and specialV6 stays refused.
var privateBlocks = prefixes(
	"10.0.0.0/8",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"::1/128",
	"fc00::/7",
)

// cloudMetadataHosts holds the metadata endpoints of cloud platforms that lie
// inside privateBlocks, so that AllowPrivate does not open them. Each entry is
// one host the platform's own documentation names; an endpoint no entry names is
// not covered.
var cloudMetadataHosts = prefixes(
	"100.100.100.200/32",
	"fd00:ec2::254/128",
	"fd20:ce::254/128",
	"fd00:c1::a9fe:a9fe/128",
)

var (
	// globalUnicastV6 is the only block of IPv6 space allocated for global
	// unicast use.
	globalUnicastV6 = netip.MustParsePrefix("2000::/3")

	nat64WellKnown = netip.MustParsePrefix("64:ff9b::/96")

	nat64LocalUse = netip.MustParsePrefix("64:ff9b:1::/48")

	teredo = netip.MustParsePrefix("2001::/32")

	sixToFour = netip.MustParsePrefix("2002::/16")
)

func prefixes(blocks ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(blocks))
	for i, b := range blocks {
		out[i] = netip.MustParsePrefix(b)
	}
	return out
}

func within(addr netip.Addr, blocks []netip.Prefix) bool {
	for _, b := range blocks {
		if b.Contains(addr) {
			return true
		}
	}
	return false
}

// Permitted reports whether a connection to addr is allowed: a public unicast
// address, and with allowLoopback 127.0.0.0/8 and ::1 too; a loopback address
// inside NAT64 or 6to4 stays refused. The zero Addr is not permitted.
func Permitted(addr netip.Addr, allowLoopback bool) bool {
	return admit(addr, allowLoopback, false)
}

// PermittedBy reports whether a client built by [New] with o would connect to
// addr: the same judgement the client makes at connection time, with
// AllowLoopback and AllowPrivate as [Options] describes them. RootCAs plays no
// part. The zero Addr is not permitted.
func PermittedBy(addr netip.Addr, o Options) bool {
	return admit(addr, o.AllowLoopback, o.AllowPrivate)
}

// admit is [Permitted] with the private blocks of [Options].AllowPrivate
// optionally opened. Under allowPrivate a native address in privateBlocks is
// admitted unless it is one of cloudMetadataHosts, and loopback is admitted,
// which allowPrivate contains. An address wrapped in an IPv6 form is judged by
// what it wraps and, apart from the IPv4-mapped form that is unmapped first, is
// never admitted as private: the private blocks are only opened for addresses
// the host can connect to directly.
func admit(addr netip.Addr, allowLoopback, allowPrivate bool) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.WithZone("").Unmap()
	if addr.IsLoopback() {
		return allowLoopback || allowPrivate
	}
	if addr.Is4() {
		return publicV4(addr) || allowPrivate && privateOpened(addr)
	}

	switch {
	case teredo.Contains(addr), nat64LocalUse.Contains(addr):
		return false
	case nat64WellKnown.Contains(addr):
		b := addr.As16()
		return publicV4(netip.AddrFrom4([4]byte(b[12:16])))
	case sixToFour.Contains(addr):
		b := addr.As16()
		return publicV4(netip.AddrFrom4([4]byte(b[2:6])))
	}
	if allowPrivate && privateOpened(addr) {
		return true
	}
	return addr.IsGlobalUnicast() && globalUnicastV6.Contains(addr) && !within(addr, specialV6)
}

// privateOpened reports whether addr is in a block [Options].AllowPrivate opens
// and is not a known cloud metadata host.
func privateOpened(addr netip.Addr) bool {
	return within(addr, privateBlocks) && !within(addr, cloudMetadataHosts)
}

// publicV4 judges an IPv4 address; the caller has already settled loopback.
func publicV4(addr netip.Addr) bool {
	return addr.IsGlobalUnicast() && !within(addr, specialV4)
}
