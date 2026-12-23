package people

import "cmaestro-api/internal/api/transport/http/docs"

func document(base string) {
	text := docs.Schema{Type: "string"}
	object := func(required []string, fields map[string]docs.Schema) *docs.RequestBody {
		return &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{Type: "object", Required: required, Properties: fields}}}}
	}
	add := func(method, path, id, summary, status string, body *docs.RequestBody, query ...docs.Query) {
		docs.Register(method, base+path, docs.RouteMeta{
			ID: id, Summary: summary, RequestBody: body, Query: query,
			Responses: map[string]docs.Response{status: {Description: "Done"}, "400": {Description: "Invalid request"}, "403": {Description: "Not allowed"}},
		})
	}
	named := object([]string{"name"}, map[string]docs.Schema{"name": text})
	token := object([]string{"name"}, map[string]docs.Schema{"name": text, "expires_in": text})

	add("GET", "/users", "ListUsers", "List the users", "200", nil)
	add("POST", "/users", "CreateUser", "Create a user", "201", object([]string{"name"}, map[string]docs.Schema{"name": text, "email": text}))
	add("PATCH", "/users/{user}", "UpdateUser", "Change the email of a user, or disable them", "200", object(nil, map[string]docs.Schema{"email": text, "disabled": {Type: "boolean"}}))
	add("GET", "/users/{user}/tokens", "ListUserTokens", "List the personal tokens of a user", "200", nil)
	add("POST", "/users/{user}/tokens", "CreateUserToken", "Create a personal token for a user; its secret is shown once", "201", token)
	add("DELETE", "/users/{user}/tokens/{token}", "RevokeUserToken", "Revoke a personal token of a user", "204", nil)
	add("GET", "/groups", "ListGroups", "List the groups and their members", "200", nil)
	add("POST", "/groups", "CreateGroup", "Create a group", "201", named)
	add("DELETE", "/groups/{group}", "DeleteGroup", "Delete a group and the roles it gives", "204", nil)
	add("PUT", "/groups/{group}/members/{user}", "AddGroupMember", "Add a user to a group", "204", nil)
	add("DELETE", "/groups/{group}/members/{user}", "RemoveGroupMember", "Remove a user from a group", "204", nil)
	add("GET", "/roles", "ListRoles", "List the roles that users and groups have", "200", nil)
	add("POST", "/roles", "AssignRole", "Give a role to a user or a group, on a project or a pattern such as shop/prod", "201",
		object([]string{"role"}, map[string]docs.Schema{"user": text, "group": text, "role": text, "on": text}))
	add("DELETE", "/roles/{id}", "RemoveRole", "Take a role back", "204", nil)
	add("GET", "/limits/{project}", "GetLimit", "Get what the functions of a project may do at most", "200", nil)
	add("PUT", "/limits/{project}", "SetLimit", "Set what the functions of a project may do at most", "200",
		object([]string{"allow"}, map[string]docs.Schema{"allow": {Type: "array", Items: &text}}))
	add("DELETE", "/limits/{project}", "ResetLimit", "Go back to the default limit", "200", nil)
	add("GET", "/access", "CheckAccess", "Tell whether a user or a function could do something, and why", "200", nil,
		docs.Query{Name: "action", Required: true, Description: "such as project.delete"},
		docs.Query{Name: "on", Description: "project, project/environment or project/environment/function"},
		docs.Query{Name: "user", Description: "name of a user"},
		docs.Query{Name: "as", Description: "a function, as project/environment/function"})
	add("GET", "/me", "WhoAmI", "Tell who is calling, and their rights", "200", nil)
	add("GET", "/me/tokens", "ListMyTokens", "List your personal tokens", "200", nil)
	add("POST", "/me/tokens", "CreateMyToken", "Create a personal token for yourself; its secret is shown once", "201", token)
	add("DELETE", "/me/tokens/{token}", "RevokeMyToken", "Revoke one of your personal tokens", "204", nil)
}
