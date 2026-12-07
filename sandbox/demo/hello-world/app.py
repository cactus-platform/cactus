"""The smallest project: one GET and one POST function."""

from cactuskit import ApiMethod, cactuize


@cactuize(method=ApiMethod.GET)
def hello(name="world"):
    print(f"saying hello to {name}")  # shows up in `cactus logs`
    return {"hello": name}


@cactuize(method=ApiMethod.POST)
def echo(**body):
    return {"you_sent": body}
