package api

import (
	"os"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

var (
	defaultOwnerBcryptCostForTest        int
	defaultOwnerDummyPasswordHashForTest string
)

func TestMain(m *testing.M) {
	// Capture production defaults before lowering work factor for unit tests.
	defaultOwnerBcryptCostForTest = ownerBcryptCost
	defaultOwnerDummyPasswordHashForTest = ownerDummyPasswordHash

	ownerBcryptCost = bcrypt.MinCost
	hash, err := bcrypt.GenerateFromPassword([]byte("drey-invalid-password-placeholder"), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	ownerDummyPasswordHash = string(hash)
	os.Exit(m.Run())
}

func TestOwnerBcryptDefaultCostIsDefaultCost(t *testing.T) {
	t.Parallel()
	if defaultOwnerBcryptCostForTest != bcrypt.DefaultCost {
		t.Fatalf("production default ownerBcryptCost = %d, want bcrypt.DefaultCost (%d)", defaultOwnerBcryptCostForTest, bcrypt.DefaultCost)
	}
	cost, err := bcrypt.Cost([]byte(defaultOwnerDummyPasswordHashForTest))
	if err != nil {
		t.Fatalf("bcrypt.Cost(dummyPasswordHash) error = %v", err)
	}
	if cost != bcrypt.DefaultCost {
		t.Fatalf("production dummyPasswordHash cost = %d, want bcrypt.DefaultCost (%d)", cost, bcrypt.DefaultCost)
	}
	if ownerBcryptCost != bcrypt.MinCost {
		t.Fatalf("test hook ownerBcryptCost = %d, want bcrypt.MinCost (%d)", ownerBcryptCost, bcrypt.MinCost)
	}
}
