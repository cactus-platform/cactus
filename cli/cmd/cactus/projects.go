package main

import (
	"bufio"
	"context"
	"fmt"
	"strings"

	"github.com/cactus-platform/cactus/cli/client"
)

// list shows what a project serves, one function per line.
func (a *app) list(ctx context.Context, cl *client.Client, args []string) error {
	fs := a.flags("list")
	proj := fs.String("project", "", "project id")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageErr("usage: cactus list [--project id]")
	}
	id, err := project(*proj, ".")
	if err != nil {
		return err
	}
	envs, err := cl.Environments(ctx, id)
	if err != nil {
		return err
	}
	if len(envs) == 0 {
		fmt.Fprintln(a.err, "nothing is deployed yet")
	}
	for _, e := range envs {
		if len(e.Functions) == 0 {
			fmt.Fprintf(a.out, "%-16s (no functions)\n", e.Name)
		}
		for _, f := range e.Functions {
			fmt.Fprintf(a.out, "%-16s %-24s %s\n", e.Name, f.Name, strings.Join(f.Routes, ", "))
		}
	}
	return nil
}

func (a *app) projectCmd(ctx context.Context, cl *client.Client, args []string) error {
	if len(args) == 0 {
		return usageErr("usage: cactus project list|create|edit|delete")
	}
	sub, rest := args[0], args[1:]
	fs := a.flags("project " + sub)
	var name *string
	var yes, force *bool
	switch sub {
	case "edit":
		name = fs.String("name", "", "the new name (required)")
	case "delete":
		yes = fs.Bool("yes", false, "do not ask for confirmation")
		force = fs.Bool("force", false, "delete even while a build is running")
	}
	pos, err := parse(fs, rest)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		list, err := cl.ListProjects(ctx)
		if err != nil {
			return err
		}
		for _, p := range list {
			fmt.Fprintf(a.out, "%s  %-32s %s\n", p.ID, p.Name, p.Status)
		}
		return nil
	case "create":
		if len(pos) != 1 {
			return usageErr("usage: cactus project create <name>")
		}
		p, err := cl.CreateProject(ctx, pos[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(a.err, "project %s created; deploy to it with: cactus deploy --project %s\n", p.Name, p.ID)
		fmt.Fprintln(a.out, p.ID)
		return nil
	case "edit":
		if len(pos) != 1 || *name == "" {
			return usageErr("usage: cactus project edit <id or name> --name <new name>")
		}
		p, err := find(ctx, cl, pos[0])
		if err != nil {
			return err
		}
		if _, err := cl.RenameProject(ctx, p.ID, *name); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "%s renamed to %s\n", p.Name, *name)
		return nil
	case "delete":
		if len(pos) != 1 {
			return usageErr("usage: cactus project delete <id or name>")
		}
		p, err := find(ctx, cl, pos[0])
		if err != nil {
			return err
		}
		if !*yes {
			fmt.Fprintf(a.err, "This deletes %s with its functions, secrets and history, for good.\nType its name to confirm: ", p.Name)
			typed, _ := bufio.NewReader(a.stdin).ReadString('\n') // no input is a wrong answer
			if strings.TrimSpace(typed) != p.Name {
				return fmt.Errorf("the name does not match: nothing was deleted")
			}
		}
		if err := cl.DeleteProject(ctx, p.ID, *force); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "%s deleted\n", p.Name)
		return nil
	}
	return usageErr("unknown project command %q (list, create, edit or delete)", sub)
}

// find returns the project with an id or a name. Both are unique, and a name
// never looks like an id.
func find(ctx context.Context, cl *client.Client, ref string) (client.Project, error) {
	list, err := cl.ListProjects(ctx)
	if err != nil {
		return client.Project{}, err
	}
	for _, p := range list {
		if p.ID == ref || p.Name == ref {
			return p, nil
		}
	}
	return client.Project{}, fmt.Errorf("no project %q", ref)
}
