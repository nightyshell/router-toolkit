# Кросс-сборка rtk. Go не требует тулчейна целевой платформы: CGO_ENABLED=0 даёт
# статический бинарник без зависимости от libc Entware.
VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo dev)
LDFLAGS := -s -w -buildid= -X main.version=$(VERSION)
GOFLAGS := -trimpath
TAGS    ?=
OUT     := artifacts

# цель = <entware-arch>:<GOARCH>:<доп. переменные>
TARGETS := aarch64-k3.10:arm64: \
           mipselsf-k3.4:mipsle:GOMIPS=softfloat \
           mipssf-k3.4:mips:GOMIPS=softfloat

.PHONY: all test vet sizes clean ipk
all: vet test $(foreach t,$(TARGETS),build-$(word 1,$(subst :, ,$(t))))

build-%:
	@t='$(filter $*:%,$(TARGETS))'; goarch=$$(echo $$t | cut -d: -f2); extra=$$(echo $$t | cut -d: -f3); \
	mkdir -p $(OUT)/$*; \
	echo ">> $* (GOARCH=$$goarch $$extra)"; \
	env CGO_ENABLED=0 GOOS=linux GOARCH=$$goarch $$extra go build $(GOFLAGS) -tags '$(TAGS)' -ldflags '$(LDFLAGS)' -o $(OUT)/$*/rtk ./cmd/rtk

vet:
	go vet ./...
test:
	go test ./...

sizes:
	@for f in $(OUT)/*/rtk; do printf '%-28s %8d байт  gzip %8d\n' $$f $$(stat -c%s $$f) $$(gzip -9c $$f | wc -c); done

ipk: all
	./scripts/build-ipk.sh $(VERSION) $(OUT)

clean:
	rm -rf $(OUT)
