package auth

import "testing"

func TestCheck(t *testing.T) {
	for _, weak := range []string{
		"short1", "password", "Password123!", "P@ssw0rd", "p@ssw0rd2024", "Welcome@2024", "admin@12345",
		"qwertyuiop", "12345678", "87654321", "abcdefgh", "1q2w3e4r", "aaaaaaaa", "abababab",
		"98765012", "ravi1234", "Ravi@2024", "netration1",
	} {
		if Check(weak, "ravi", 8) == nil {
			t.Errorf("%q was accepted", weak)
		}
	}
	for _, good := range []string{
		"correct horse battery", "mango-ladder-42", "e2e-admin-password", "e2e-user-password",
		"demo-password-only", "tR7!qz-Lm2", "483920175566",
	} {
		if err := Check(good, "admin", 8); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	if Check("mango-ladder", "asha", 14) == nil {
		t.Error("the longer minimum was ignored")
	}
}
