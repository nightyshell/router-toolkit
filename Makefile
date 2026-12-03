# Необязательная обёртка: всё делают скрипты в scripts/ (make на роутере/в CI может отсутствовать).
.PHONY: all test release ipk clean
all:
	./scripts/build.sh
test:
	go vet ./... && go test ./...
release:
	./scripts/release.sh
ipk:
	./scripts/build-ipk.sh $${VERSION:-0.1.0-dev}
clean:
	rm -rf artifacts artifacts-min release installer-fork/out-installer
