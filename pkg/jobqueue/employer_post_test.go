package jobqueue

import "testing"

func TestNetworkKeyOf(t *testing.T) {
	if NetworkKeyOf("2001:db8:1:2::5") != NetworkKeyOf("2001:db8:1:2:ffff::1") {
		t.Fatal("one IPv6 /64 is one network")
	}
	if NetworkKeyOf("2001:db8:1:2::5") == NetworkKeyOf("2001:db8:1:3::5") {
		t.Fatal("another /64 is another network")
	}
	if NetworkKeyOf("41.90.1.2") == NetworkKeyOf("41.90.1.3") || NetworkKeyOf("::ffff:41.90.1.2") != NetworkKeyOf("41.90.1.2") {
		t.Fatal("IPv4 is per address, mapped or not")
	}
	if NetworkKeyOf("unknown") != "" {
		t.Fatal("no key for an invalid address")
	}
}
