from cactuskit import ApiMethod, cactuize


@cactuize(method=ApiMethod.GET)
def hello(name="world"):
    print(f"saying hello to {name}")
    return {"hello": name}


@cactuize(method=ApiMethod.POST)
def echo(**kwargs):
    return {"echo": kwargs}
