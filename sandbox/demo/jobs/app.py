"""Work that nobody waits for: a queue, a schedule, retries, and what to do when it finally fails."""

from cactuskit import cactuize, cactus, cron, current_run, http, queue


@cactuize(triggers=[http("POST", "/")], network="cactus")
def signup(email: str, remind_after: int = 30):
    """Answers at once. The mails are sent later."""
    welcome = cactus.enqueue("mail", {"to": email, "subject": "Welcome"})
    reminder = cactus.enqueue("mail", {"to": email, "subject": "Still there?"}, delay=remind_after)
    return {"welcome": welcome, "reminder": reminder}


@cactuize(triggers=[queue("mail")], retries=2, on_success=[queue("sent")], on_error=[queue("alerts")])
def send(to: str, subject: str):
    run = current_run()
    print(f"attempt {run.attempt}: {subject!r} to {to}")
    if to.startswith("flaky") and run.attempt == 1:
        raise ConnectionError("the mail server hung up")  # the second attempt works
    if "@" not in to:
        raise ValueError(f"{to} is no address")  # no attempt works
    # A Run can happen twice after a crash. Its id stays the same: a real mail server could
    # take it as the key that keeps it from sending the same mail again.
    return {"to": to, "key": run.id}


@cactuize(triggers=[queue("sent")])
def record(to: str, key: str):
    print(f"sent to {to} ({key})")


@cactuize(triggers=[queue("alerts")])
def alert(function: str, input: dict, error: dict):
    print(f"{function} gave up on {input}: {error['message']}")


@cactuize(triggers=[cron("*/5 * * * *")])
def heartbeat():
    print(f"every five minutes, this time for {current_run().scheduled_at}")
