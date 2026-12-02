package jobqueue

import "testing"

func TestNetworkKeyOf(t *testing.T) {
	k := []byte("secret")
	if NetworkKeyOf(k, "2001:db8:1:2::5") != NetworkKeyOf(k, "2001:db8:1:2:ffff::1") {
		t.Fatal("one IPv6 /64 is one network")
	}
	if NetworkKeyOf(k, "2001:db8:1:2::5") == NetworkKeyOf(k, "2001:db8:1:3::5") {
		t.Fatal("another /64 is another network")
	}
	if NetworkKeyOf(k, "41.90.1.2") == NetworkKeyOf(k, "41.90.1.3") || NetworkKeyOf(k, "::ffff:41.90.1.2") != NetworkKeyOf(k, "41.90.1.2") {
		t.Fatal("IPv4 is per address, mapped or not")
	}
	if NetworkKeyOf([]byte("other"), "41.90.1.2") == NetworkKeyOf(k, "41.90.1.2") {
		t.Fatal("the key depends on the secret")
	}
	if NetworkKeyOf(nil, "41.90.1.2") != "" || NetworkKeyOf(k, "unknown") != "" {
		t.Fatal("no key without a secret or a valid address")
	}
}
