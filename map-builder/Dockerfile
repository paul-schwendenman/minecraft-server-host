FROM --platform=$BUILDPLATFORM golang:1.25 AS cli
WORKDIR /src
COPY minecraftctl/go.mod minecraftctl/go.sum ./
RUN go mod download
COPY minecraftctl/cmd cmd
COPY minecraftctl/internal internal
COPY minecraftctl/pkg pkg
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /minecraftctl ./cmd/minecraftctl

FROM ubuntu:26.04 AS tools
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl bzip2
RUN curl -fsSL https://github.com/restic/restic/releases/download/v0.18.1/restic_0.18.1_linux_amd64.bz2 -o restic.bz2 && \
    echo '680838f19d67151adba227e1570cdd8af12c19cf1735783ed1ba928bc41f363d  restic.bz2' | sha256sum -c - && \
    bunzip2 restic.bz2 && chmod +x /restic
ARG UNMINED_SHA256
RUN --mount=type=bind,from=artifact,target=/artifact \
    echo "$UNMINED_SHA256  /artifact/unmined" | sha256sum -c - && \
    mkdir /unmined && tar xzf /artifact/unmined --strip-components=1 -C /unmined && chmod +x /unmined/unmined-cli

FROM ubuntu:26.04
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates libicu78 libgssapi-krb5-2 libstdc++6 python3-boto3 python3-yaml && \
    rm -rf /var/lib/apt/lists/* && useradd -m -u 25565 builder
COPY --from=tools /restic /usr/local/bin/
COPY --from=tools /unmined /opt/unmined
COPY --from=cli /minecraftctl /usr/local/bin/
USER builder
WORKDIR /home/builder
RUN test -x /usr/local/bin/minecraftctl && test -x /usr/local/bin/restic && test -x /opt/unmined/unmined-cli
COPY map-builder/automatic.py /opt/automatic.py
COPY map-builder/run.py /opt/map-builder.py
ENTRYPOINT ["python3", "-u", "/opt/map-builder.py"]
