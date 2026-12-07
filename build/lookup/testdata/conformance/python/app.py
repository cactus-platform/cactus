from cactuskit import ApiMethod, Resources, cactuize, http


@cactuize()
def hello(name: str = "world"):
    return {"hello": name}


@cactuize(method=ApiMethod.POST)
def create(order: dict):
    return {"created": order}


@cactuize(entries=[http("get", "/{id}")], resources=Resources(memory="512Mi", timeout="10s"))
def item(id: str):
    return {"id": id}
