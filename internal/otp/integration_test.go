package otp

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Explicitly opt in: this installs the embedded runtime and public checkpoint.
func TestRealGLiNERSmall(t *testing.T) {
	if os.Getenv("POSTE_TEST_REAL_OTP") != "1" {
		t.Skip("requires explicitly enabled local model")
	}
	c := NewClient()
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for _, tc := range []struct {
		name, text string
		want       []string
	}{
		{"single-use", "Your single-use code is: 004219", []string{"004219"}},
		{"multiple", "Login code: 004219. Security code: 883104.", []string{"004219", "883104"}},
		{"coupon", "Your single-use discount code is SAVE20.", nil},
		{"long", strings.Repeat("An ordinary update about the service. ", 100) + "Your single-use code is: 004219", []string{"004219"}},
		{"long-multiple", "Your login code is 004219. " + strings.Repeat("An ordinary update about the service. ", 40) + "Your login code is 883104.", []string{"004219", "883104"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := time.Now()
			matches, err := c.Extract(ctx, tc.text)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range matches {
				got = append(got, m.Text)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("codes=%v want=%v", got, tc.want)
			}
			t.Logf("local extraction: %s", time.Since(started))
		})
	}
}
