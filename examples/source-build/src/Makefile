CC ?= cc
CFLAGS ?= -O2 -Wall -Wextra
BUILD_DIR ?= build
PREFIX ?= /usr

.PHONY: all check install
all: $(BUILD_DIR)/hello-source

$(BUILD_DIR)/hello-source: hello.c
	mkdir -p "$(BUILD_DIR)"
	$(CC) $(CFLAGS) hello.c -o "$@"

check: all
	test "$$("$(BUILD_DIR)/hello-source")" = "Hello from an ADPM source build!"

install: all
	install -d "$(DESTDIR)$(PREFIX)/bin"
	install -m 0755 "$(BUILD_DIR)/hello-source" "$(DESTDIR)$(PREFIX)/bin/hello-source"
