from cactuskit import ApiMethod, ApiProtocol, Resources, Socket, SocketEvent, cactuize, cron, http, queue, webhook, websocket


@cactuize()
def hello(name: str = "world"):
    return {"hello": name}


@cactuize(method=ApiMethod.POST)
def create(order: dict):
    return {"created": order}


@cactuize(triggers=[http("get", "/{id}")], resources=Resources(memory="512Mi", timeout="10s"),
          cache="5m", vary=["accept-language", "x-tier"])
def item(id: str):
    return {"id": id}


@cactuize(
    visibility=["project", "tools/prod/mcp"],
    scopes=["cactus.v1.project.get", "cactus.role.viewer@shop"],
    network="cactus",
    warm=0,
    attributes={"example.v1": {"tool": True, "order": 2, "args": {"text": "The text to measure"}}, "owner.team": "core"},
)
def described(text: str):
    """Counts characters, words and lines.

    A second paragraph.
    """
    return len(text)


@cactuize(triggers=[websocket("/{room}")])
def chat(event: SocketEvent):
    return event.message


@cactuize(protocol=ApiProtocol.WS, stateful=True)
async def talk(socket: Socket):
    async for message in socket:
        socket.send(message)


@cactuize(prefix="manage", visibility="private", network="cactus", warm=1, resources=Resources(memory="256Mi"),
          retries=2, on_error=[queue("alerts")], attributes={"owner.team": "core"})
class Admin:
    @cactuize(triggers=[http("DELETE", "/{id}")], attributes={"kind": "admin"})
    def remove(self, id: str):
        """Removes someone."""
        return id

    @cactuize(triggers=[cron("0 3 * * *", "Europe/Paris"), cron("@daily"), queue("clean"), webhook("github", secret="CLEAN_SECRET")], warm=0,
              resources=Resources(memory="64Mi"), retries=0, on_success=[create], on_error=[])
    def clean(self): ...


@cactuize(workflow=True)
def buy(id: str):
    return id
