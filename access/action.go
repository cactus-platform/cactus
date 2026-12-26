// Package access decides whether an identity may do an action on a resource.
//
// It knows nothing of HTTP or databases: callers load what a decision needs and
// get back an answer with its reason. What nothing allows is refused.
package access

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Action is something that can be allowed, such as cactus.v1.project.get.
type Action string

// Actions a Function can ask for in its scopes.
const (
	ProjectList       Action = "cactus.v1.project.list"
	ProjectGet        Action = "cactus.v1.project.get"
	ProjectCreate     Action = "cactus.v1.project.create"
	ProjectUpdate     Action = "cactus.v1.project.update"
	ProjectDeploy     Action = "cactus.v1.project.deploy"
	ProjectDelete     Action = "cactus.v1.project.delete"
	BindingGet        Action = "cactus.v1.binding.get"
	BindingSet        Action = "cactus.v1.binding.set"
	EnvironmentList   Action = "cactus.v1.environment.list"
	EnvironmentGet    Action = "cactus.v1.environment.get"
	EnvironmentRetire Action = "cactus.v1.environment.retire"
	VariableList      Action = "cactus.v1.variable.list"
	VariableGet       Action = "cactus.v1.variable.get"
	VariableSet       Action = "cactus.v1.variable.set"
	VariableDelete    Action = "cactus.v1.variable.delete"
	FunctionList      Action = "cactus.v1.function.list"
	FunctionGet       Action = "cactus.v1.function.get"
	FunctionInvoke    Action = "cactus.v1.function.invoke"
	LogRead           Action = "cactus.v1.log.read"
	TelemetryRead     Action = "cactus.v1.telemetry.read"
)

// PlatformAdmin covers users, groups, tokens, role assignments and limits. It is
// not a scope: no Function can ask for it, whoever it acts for.
const PlatformAdmin Action = "cactus.v1.platform.admin"

var (
	reading = []Action{
		ProjectList, ProjectGet, BindingGet, EnvironmentList, EnvironmentGet,
		VariableList, VariableGet, FunctionList, FunctionGet,
	}
	deploying = []Action{ProjectUpdate, ProjectDeploy, VariableSet, VariableDelete}
	owning    = []Action{ProjectDelete, BindingSet, EnvironmentRetire}
	scopable  = slices.Concat(reading, deploying, owning, []Action{ProjectCreate, FunctionInvoke, LogRead, TelemetryRead})
)

// partial are the actions on a project that access to a part of it is enough
// for: someone with rights on one environment has to find it.
var partial = NewActions(ProjectList, ProjectGet, EnvironmentList)

// Actions is a set of actions.
type Actions map[Action]bool

// NewActions returns the set of list.
func NewActions(list ...Action) Actions {
	out := Actions{}
	for _, a := range list {
		out[a] = true
	}
	return out
}

// Changes reports whether a does more than read or invoke. A Function may only
// do such an action for a person.
func (a Action) Changes() bool {
	return !slices.Contains(reading, a) && a != FunctionInvoke && a != LogRead && a != TelemetryRead
}

const (
	actionPrefix = "cactus.v1."
	rolePrefix   = "cactus.role."
)

// roles are the built-in roles, by the name that follows rolePrefix.
var roles = map[string]Actions{
	"viewer":    NewActions(reading...),
	"invoker":   NewActions(FunctionInvoke),
	"logReader": NewActions(LogRead, TelemetryRead),
	"deployer":  NewActions(slices.Concat(reading, deploying, []Action{FunctionInvoke, LogRead, TelemetryRead})...),
	"owner":     NewActions(slices.Concat(reading, deploying, owning, []Action{FunctionInvoke, LogRead, TelemetryRead})...),
}

// Role returns the actions of a built-in role such as "viewer".
func Role(name string) (Actions, bool) {
	a, ok := roles[name]
	return maps.Clone(a), ok
}

// RoleNames lists the built-in roles in order.
func RoleNames() []string { return slices.Sorted(maps.Keys(roles)) }

// Everything is every action, administration included.
func Everything() Actions {
	return NewActions(append(slices.Clone(scopable), PlatformAdmin)...)
}

// actionsOf reads the name of an action or of a role.
func actionsOf(name string) (Actions, error) {
	if role, ok := strings.CutPrefix(name, rolePrefix); ok {
		if a, ok := Role(role); ok {
			return a, nil
		}
		return nil, fmt.Errorf("unknown role %q (one of %s)", name, strings.Join(RoleNames(), ", "))
	}
	if strings.Contains(name, "*") {
		return nil, fmt.Errorf("%q: an action cannot contain a wildcard, use a role such as %sviewer", name, rolePrefix)
	}
	if !slices.Contains(scopable, Action(name)) {
		hint := ""
		if !strings.HasPrefix(name, actionPrefix) {
			hint = ": actions start with " + actionPrefix
		}
		return nil, fmt.Errorf("unknown action %q%s", name, hint)
	}
	return NewActions(Action(name)), nil
}
