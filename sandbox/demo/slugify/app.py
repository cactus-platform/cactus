"""A third-party dependency, installed from requirements.txt at build time."""

from cactuskit import ApiMethod, HttpStatus, cactuize
from slugify import slugify


@cactuize(method=ApiMethod.GET)
def slug(title=""):
    if not title:
        return HttpStatus.HTTP_CUSTOM(400), {"error": "pass ?title=..."}
    return {"slug": slugify(title)}
