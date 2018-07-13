package catapult

import (
	"fmt"

	uuid "github.com/satori/go.uuid"
)

// UUIDGenerator produces UUIDs
type UUIDGenerator interface {
	Create() string
}

type DefaultUUIDGenerator struct{}

// Create impelements UUIDGenerator.
func (g *DefaultUUIDGenerator) Create() string {
	return uuid.NewV4().String()
}

// FakeUUIDGenerator produces dummy uuids for testing.
type FakeUUIDGenerator struct {
	counter int
}

// Create impelements UUIDGenerator.
func (g *FakeUUIDGenerator) Create() string {
	dummyUUID := fmt.Sprintf("dummy_guid_%d", g.counter)
	g.counter++
	return dummyUUID
}
