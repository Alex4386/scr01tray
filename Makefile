# The project's version: VERSION, unless set (CI sets it from the tag).
VERSION ?= $(shell cat VERSION)
# The app, built for Apple silicon and Intel and signed (scripts/make-app.sh).
# VERSION and BUILD_NUMBER set its version; SIGN_IDENTITY its certificate.
app:
	scripts/make-app.sh

# The app make app built, in a disk image beside a link to Applications (pip install dmgbuild).
# Signed as the app is; an app signed ad hoc leaves it unsigned.
dmg:
	rm -f build/SCR01Tray.dmg
	# The window's arrow, drawn from scripts/dmg-background.svg at 1x and 2x into one Retina TIFF (sips reads SVG).
	sips -s format png scripts/dmg-background.svg --out build/dmg-background.png >/dev/null
	sips -s format png -z 640 1080 scripts/dmg-background.svg --out build/dmg-background@2x.png >/dev/null
	tiffutil -cathidpicheck build/dmg-background.png build/dmg-background@2x.png -out build/dmg-background.tiff
	dmgbuild -s scripts/dmg.py -D app=build/SCR01Tray.app -D background=build/dmg-background.tiff "SCR01 Tray" build/SCR01Tray.dmg
	id=$$(codesign -dvv build/SCR01Tray.app 2>&1 | sed -n 's/^Authority=//p' | head -1); \
	if [ -n "$$id" ]; then codesign --timestamp --sign "$$id" build/SCR01Tray.dmg; fi

# Regenerates the Go and Swift code for proto/ (buf, protoc-gen-go, protoc-gen-swift).
proto:
	buf lint
	buf generate

# The Go core's tests.
test:
	go vet -tags client ./...
	go vet -tags companion,terminal,root ./...
	go test -race -tags client,companion,terminal ./...

# The Android companion (android/companion), with libscr01tray.so built by Gradle for it
# (android/buildSrc). Needs the Android SDK with NDK 30 (ANDROID_HOME) and a JDK 17+.
ANDROID_HOME ?= $(HOME)/Library/Android/sdk
# The release key, when this machine has it: local builds then update, and are updated
# by, the released companion. Without it Gradle uses the debug key, and Android refuses
# to update between the two.
SIGNING ?= $(HOME)/.config/scr01tray/android-signing
SIGNING_ENV = $(if $(wildcard $(SIGNING)/scr01tray-companion.jks),SCR01_ANDROID_KEYSTORE_FILE=$(SIGNING)/scr01tray-companion.jks SCR01_ANDROID_KEYSTORE_PASS="$$(cat $(SIGNING)/password.txt)")

companion:
	mkdir -p build
	cd android && ANDROID_HOME=$(ANDROID_HOME) $(SIGNING_ENV) ./gradlew -q :companion:assembleRelease -Pscr01.version=$(VERSION)
	cp android/companion/build/outputs/apk/release/companion-release.apk build/SCR01TrayCompanion.apk
	# The disk image build bundles both, to offer the update to an older companion.
	echo $(VERSION) > build/SCR01TrayCompanion.version

.PHONY: app dmg proto test companion
