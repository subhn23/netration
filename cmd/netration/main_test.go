package main

import (
	"slices"
	"strings"
	"testing"
)

func TestSeveralInterfaces(t *testing.T) {
	lans := interfaces("lan0, lan0.20")
	if !slices.Equal(lans, []string{"lan0", "lan0.20"}) {
		t.Fatalf("%q", lans)
	}
	arp := "IP address HW type Flags HW address Mask Device\n" +
		"10.30.0.9 0x1 0x2 aa:bb:cc:dd:ee:ff * lan0.20\n" +
		"10.99.0.9 0x1 0x2 aa:bb:cc:dd:ee:01 * wan0\n"
	if mac, err := findMAC(strings.NewReader(arp), lans, "10.30.0.9"); err != nil || mac != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("%q %v", mac, err)
	}
	if _, err := findMAC(strings.NewReader(arp), lans, "10.99.0.9"); err == nil {
		t.Error("found a device that is not on a client network")
	}
}
