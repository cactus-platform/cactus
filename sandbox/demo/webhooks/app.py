"""A webhook of GitHub. Cactus checks the signature, so only signed calls get here."""

from cactuskit import cactuize, webhook


@cactuize(triggers=[webhook("github", secret="GITHUB_SECRET")])
def on_github(payload: dict, event: str, delivery: str):
    repository = payload.get("repository", {}).get("full_name", "?")
    if event == "push":
        commits = payload.get("commits", [])
        print(f"{repository}: {len(commits)} commits on {payload['ref']} ({delivery})")
        return {"commits": len(commits)}
    print(f"{repository}: {event}, nothing to do")
    return {"ignored": event}
