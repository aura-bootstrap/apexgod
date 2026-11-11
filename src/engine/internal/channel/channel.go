package channel

import (
	"fmt"
	"strings"
)

type ID string

const (
	User  ID = "user"
	Dev   ID = "dev"
	Admin ID = "admin"
)

type Spec struct {
	ID ID
}

func Parse(raw string) (Spec, error) {
	switch ID(strings.ToLower(strings.TrimSpace(raw))) {
	case User:
		return Spec{ID: User}, nil
	case Dev:
		return Spec{ID: Dev}, nil
	case Admin:
		return Spec{ID: Admin}, nil
	default:
		return Spec{}, fmt.Errorf("engine channel must be one of user, dev, admin")
	}
}