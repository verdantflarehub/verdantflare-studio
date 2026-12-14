# Gin/Vue website build; all build steps use scripts/build.sh.
FROM node:24-bookworm-slim AS frontend
ARG VITE_APPCENTER_MODE=legacy
ENV VITE_APPCENTER_MODE=$VITE_APPCENTER_MODE
WORKDIR /src/frontend
COPY frontend/ ./
COPY scripts/build.sh /src/scripts/build.sh
ARG STUDIO_VERSION=
RUN bash /src/scripts/build.sh frontend

FROM golang:1.26-bookworm AS backend
WORKDIR /src
COPY go.mod go.sum ./
COPY scripts/build.sh scripts/build.sh
RUN go mod download
COPY cmd/web/ cmd/web/
COPY cmd/project/ cmd/project/
COPY cmd/workspace/ cmd/workspace/
COPY cmd/identity-admin/ cmd/identity-admin/
COPY internal/ internal/
COPY migrations/ migrations/
COPY frontend/assets.go frontend/assets.go
COPY --from=frontend /src/frontend/dist/ frontend/dist/
# Declared late so a new version only invalidates the link steps below.
ARG STUDIO_VERSION=
ARG STUDIO_REVISION=
RUN bash scripts/build.sh web --backend-only
RUN bash scripts/build.sh project
RUN bash scripts/build.sh workspace
RUN bash scripts/build.sh identity-admin

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=backend /src/build/studio-web /studio-web
COPY --from=backend /src/build/studio-project /studio-project
COPY --from=backend /src/build/studio-workspace /studio-workspace
COPY --from=backend /src/build/studio-identity-admin /identity-admin
ENV STUDIO_LISTEN=0.0.0.0:8000
EXPOSE 8000
ENTRYPOINT ["/studio-web"]
