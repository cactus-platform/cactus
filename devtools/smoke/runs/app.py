from cactuskit import cactuize, cactus, cron, http, queue


@cactuize(triggers=[http("POST", "/")], network="cactus")
def order(id):
    return cactus.request("POST", "/runs", json={"queue": "orders", "input": {"id": id}})


@cactuize(triggers=[queue("orders")], on_error=[queue("alerts")])
def send(id):
    if id == "bad":
        raise ValueError("this one always fails")
    return {"sent": id}


@cactuize(triggers=[queue("alerts")])
def alert(function, error):
    print(f"{function} failed: {error['code']}")


@cactuize(triggers=[cron("* * * * *")])
def tick():
    print("tick")
