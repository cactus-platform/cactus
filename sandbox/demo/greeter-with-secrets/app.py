"""Environment variables and a secret, declared in cactus.yaml."""

import os

from cactuskit import ApiMethod, cactuize


@cactuize(method=ApiMethod.GET)
def greet(name="world"):
    token = os.environ["API_TOKEN"]
    # secret values are masked in the logs: this prints "using token ***"
    print(f"using token {token}")
    return {"message": f"{os.environ['GREETING']}, {name}", "token_length": len(token)}
