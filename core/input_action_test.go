package core

import (
	"context"
	"errors"
	"testing"

	"github.com/preslavrachev/backoffice/middleware/auth"
)

type note struct{ ID uint }

// TestInputActionHandlerAsksForInput checks that code calling every action's
// Handler gets an error for one with input, which does not run.
func TestInputActionHandlerAsksForInput(t *testing.T) {
	//GIVEN: a resource with an action that takes input.
	runs := 0
	admin := New(nil, auth.WithNoAuth())
	admin.RegisterResource(&note{}).
		WithInputAction("send", "Send", Input(func(context.Context, any, struct{ To string }) error {
			runs++
			return nil
		}))
	resource, _ := admin.GetResource("note")

	//WHEN: its Handler is called as for any other action.
	err := resource.Actions[0].Handler(context.Background(), uint(1))

	//THEN: it says input is required and nothing runs.
	if !errors.Is(err, ErrInputRequired) || runs != 0 {
		t.Fatalf("got error %v and %d runs", err, runs)
	}
}
