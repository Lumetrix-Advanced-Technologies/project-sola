# syntax=docker/dockerfile:1.7
# owletly-brain: NLU, reply generation, embeddings and Bengali voice scripts (contract §9, port 8090).
#
#   docker build -t owletly-brain services/brain
#   docker run --rm -p 8090:8090 owletly-brain
#
# Everything works offline (rules and templates). The image carries the `llm` extra (the Anthropic SDK, used only when
# ANTHROPIC_API_KEY is set at runtime); the heavy `e5` extra (torch, model download at first use) is left out of the
# production image on purpose (kb/runbooks/deploy.md §2).
# Supply chain (beta E14): every Python package comes from requirements.lock — `pip-compile --generate-hashes`, the
# runtime dependencies of pyproject.toml with the `llm` extra plus the build back end — and pip refuses a file whose
# hash is not in the lock (--require-hashes); the project itself is then installed without resolving anything
# (--no-deps, --no-build-isolation). `make lock` regenerates it in this same Python image; CI checks that the lock
# still matches pyproject.toml. The base image is pinned by digest (deploy/prod/images.sh check keeps the digest the
# tag resolves to; the monthly bump is deploy.md §8).
# Two stages: the virtualenv is built with pip in the first and copied alone into a clean slim image, so the runtime
# carries no pip cache, no build tools and no source tree. Runs as uid 10001, read-only root filesystem friendly.
ARG PYTHON_IMAGE=python:3.12.16-slim@sha256:df5f432ededef71dda688441d1e57f631b2427541ac6cce5cf65da41745d3f76

FROM ${PYTHON_IMAGE} AS build
ENV PIP_NO_CACHE_DIR=1 PIP_DISABLE_PIP_VERSION_CHECK=1 PYTHONDONTWRITEBYTECODE=1
WORKDIR /build
RUN python -m venv /opt/brain
# the pinned, hashed dependencies first: this layer changes only when the lock does
COPY requirements.lock ./
RUN /opt/brain/bin/pip install --require-hashes --no-deps -r requirements.lock
COPY pyproject.toml README.md ./
COPY src ./src
RUN /opt/brain/bin/pip install --no-deps --no-build-isolation --no-index . \
    && /opt/brain/bin/python -c "import owletly_brain"

FROM ${PYTHON_IMAGE}
ARG VERSION=dev
LABEL org.opencontainers.image.title="owletly-brain" \
      org.opencontainers.image.description="Owletly brain: NLU, replies, embeddings, voice scripts" \
      org.opencontainers.image.vendor="Lumetrix · Owletly team" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.source="https://github.com/patihash/owletly"
RUN groupadd --system --gid 10001 owletly \
    && useradd --system --uid 10001 --gid owletly --no-create-home --shell /usr/sbin/nologin owletly \
    && install -d -o 10001 -g 10001 /var/lib/owletly-brain
COPY --from=build /opt/brain /opt/brain
# the committed scorecards and model reviews of this release (beta D4): GET /v1/info reports the newest review for the
# server's AI profile (deployment.model_review; synthetic data only, a few hundred kB)
COPY scorecards /opt/brain/scorecards
# the committed speech evaluations (beta A13): in prod a self-hosted TTS or STT starts only on a passing run of it
COPY speech-evals /opt/brain/speech-evals
ENV PATH=/opt/brain/bin:$PATH \
    OWLETLY_BRAIN_SCORECARDS_DIR=/opt/brain/scorecards \
    OWLETLY_BRAIN_SPEECH_EVALS_DIR=/opt/brain/speech-evals \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    OWLETLY_ENV=prod \
    OWLETLY_BRAIN_HOST=0.0.0.0 \
    OWLETLY_BRAIN_PORT=8090
USER 10001:10001
WORKDIR /tmp
EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD ["python", "-c", "import urllib.request,sys; sys.exit(0 if urllib.request.urlopen('http://127.0.0.1:8090/healthz', timeout=2).status == 200 else 1)"]
CMD ["owletly-brain"]
