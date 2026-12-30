# The fake Jira from the idaten repository, unchanged, at a pinned commit.
FROM golang:1.27-alpine AS build
RUN apk add --no-cache git \
 && git clone https://github.com/jaredpricedev/idaten /src \
 && git -C /src checkout 117ef0dcf6ed08bb3ece17ae2e5b9e6e7d5b7ed4
WORKDIR /src
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /fakejira ./test/fakejira

FROM scratch
COPY --from=build /fakejira /fakejira
ENTRYPOINT ["/fakejira", "-listen", ":8190"]
