import os

from cactuskit import ApiMethod, cactuize


@cactuize(method=ApiMethod.GET)
def hello(name="world"):
    print(f"saying hello to {name}")
    key = os.environ.get("API_KEY", "")
    print(f"authenticating with {key}")
    return {"hello": name, "greeting": os.environ.get("GREETING", "unset"), "key_length": len(key)}


@cactuize(method=ApiMethod.POST)
def echo(**kwargs):
    return {"echo": kwargs}
