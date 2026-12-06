# What the cactus API may do: manage and read secrets of its projects, nothing else.
# Project secrets live at <project id>/<environment>/<NAME> and sync credentials at <project id>/sync/*.
path "secret/data/*"     { capabilities = ["create", "update", "read"] }
path "secret/metadata/*" { capabilities = ["read", "list", "delete"] }
