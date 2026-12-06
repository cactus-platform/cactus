# Image builder (stopgap)

The API builds function images with `docker build` against `DOCKER_HOST`. A cluster has no
Docker daemon, so this runs docker-in-docker in a pod.

**Risk, read this:** the pod is privileged and executes the projects' own build steps
(`pip install`, base image layers). A container escape from a build is a node compromise.
It is contained as far as Kubernetes allows: its own namespace, no service account token,
no secrets, ingress only from the API, egress only to the internet (no cluster ranges).
Do not use it for code you do not trust on a shared node pool: pin it to a dedicated one
(`nodeSelector`) or replace it with rootless BuildKit or a Kata/gVisor runtime class.
