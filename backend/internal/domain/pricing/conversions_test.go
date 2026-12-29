package pricing

import "testing"

func TestConversionPrecision(t *testing.T) {
	for _, s := range []string{"", "0.000001", "999999999.999999", "10", "1.230000"} {
		if err := (Conversions{Bean: s, Point: s}).Validate(); err != nil {
			t.Errorf("valid factor %q rejected: %v", s, err)
		}
	}
	for _, s := range []string{"0", "000.000000", "0.0000001", "1000000000", "-1", "+1", "1e2", "NaN", ".5", " 1", "1."} {
		if (Conversions{Bean: s}).Validate() == nil || (Conversions{Point: s}).Validate() == nil {
			t.Errorf("accepted factor %q", s)
		}
	}
}
