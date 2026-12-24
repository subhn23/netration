package sites

import "testing"

func TestDomainAndCategory(t *testing.T) {
	for name, want := range map[string]string{
		"www.youtube.com": "youtube.com", "A.B.BBC.co.uk.": "bbc.co.uk", "portal.iitb.ac.in": "iitb.ac.in",
		"1.0.0.10.in-addr.arpa": "", "printer.local": "", "wpad": "", "nas.mycompany": "", "bad<name>.com": "",
	} {
		if got, ok := Domain(name); got != want || ok != (want != "") {
			t.Errorf("Domain(%q) = %q, %v", name, got, ok)
		}
	}
	rules, err := ParseRules("# ours\nwww.Example.com  Games\nyoutube.com Training videos\n")
	if err != nil {
		t.Fatal(err)
	}
	for domain, want := range map[string]string{
		"example.com": "Games", "youtube.com": "Training videos", "netflix.com": "Video and streaming",
		"iitb.ac.in": "Education", "unknown-site.com": Other,
	} {
		if got := Category(domain, rules); got != want {
			t.Errorf("Category(%q) = %q, want %q", domain, got, want)
		}
	}
	if _, err := ParseRules("example.com"); err == nil {
		t.Error("accepted a rule without a category")
	}
}
