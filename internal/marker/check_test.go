package marker

import "testing"

func TestCheckMarkerRoundTrips(t *testing.T) {
	in := Marker{Host: "h", Run: "r", State: Checked, Reason: CheckFailed, Check: "vuln-scan", Digest: "0123abcd"}
	m, ok := Parse("text\n\n" + in.Format())
	if !ok || m.State != Checked || m.Reason != CheckFailed || m.Check != "vuln-scan" || m.Digest != "0123abcd" || !m.Transient() {
		t.Fatalf("Parse = %+v, %v", m, ok)
	}
}

func TestCheckOfFindsTheMarkerAboveAddedText(t *testing.T) {
	line := Marker{State: Checked, Check: "scan"}.Format()
	for _, body := range []string{line, "out\n\n" + line + "\n", "out\r\n" + line + "\r\n\r\nPlease also bump go.\r\n"} {
		if m, ok := CheckOf(body); !ok || m.Check != "scan" {
			t.Errorf("CheckOf(%q) = %+v, %v", body, m, ok)
		}
	}
	for _, body := range []string{"", "text", "> " + line, Marker{State: Waiting}.Format(), Marker{State: Checked}.Format()} {
		if m, ok := CheckOf(body); ok {
			t.Errorf("CheckOf(%q) = %+v", body, m)
		}
	}
}
