"""An order that is paid, approved and shipped, written as a file, as a chain and as a function."""

from cactuskit import StepError, cactuize, chain, http, parallel, step

# The steps. They are ordinary functions, and only this project may call them.


@cactuize(triggers=[http("POST")], visibility="project")
def charge(order: str, amount: int):
    print(f"charging {amount} for {order}")
    return {"id": f"payment-{order}", "order": order, "amount": amount}


@cactuize(triggers=[http("POST")], visibility="project")
def ship(order: str):
    if order.startswith("lost"):
        raise RuntimeError("the parcel service refused it")
    return {"parcel": f"parcel-{order}"}


@cactuize(triggers=[http("POST")], visibility="project")
def refund(payment: str, why: str):
    print(f"refunding {payment}: {why}")
    return {"refunded": payment}


@cactuize(triggers=[http("POST")], visibility="project")
def receipt(id: str):
    return {"mail": f"receipt for {id}"}


@cactuize(triggers=[http("POST")], visibility="project")
def points(amount: int):
    return {"points": amount // 10}


# 1. A graph in a file: workflows/order.yaml

# 2. A chain. Each function gets the result of the one before, and the last two run at the same time.
quick_order = chain(charge, parallel(receipt, points), triggers=[http("POST")])


# 3. A function, for when the next step depends on real logic. It runs again from the top after
# each step, and gets the saved results. So everything with an effect is in a step.
@cactuize(workflow=True, triggers=[http("POST")])
def careful_order(order: str, amount: int):
    payment = step.call(charge, {"order": order, "amount": amount}, retries=3)
    if amount > 1000:
        answer = step.wait_for("approval", timeout="1d")
        if not answer["ok"]:
            step.call(refund, {"payment": payment["id"], "why": "not approved"})
            return {"state": "refused"}
    step.sleep(5)  # time to change one's mind, without an instance
    try:
        return {"state": "shipped", **step.call(ship, {"order": order}, retries=0)}
    except StepError as e:
        step.call(refund, {"payment": payment["id"], "why": e.message})
        return {"state": "refunded"}
