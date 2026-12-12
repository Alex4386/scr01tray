# The app, built for Apple silicon and Intel and signed (scripts/make-app.sh).
# VERSION and BUILD_NUMBER set its version; SIGN_IDENTITY its certificate.
app:
	scripts/make-app.sh

# The app make app built, in a disk image beside a link to Applications (pip install dmgbuild).
# Signed as the app is; an app signed ad hoc leaves it unsigned.
dmg:
	rm -f build/SCR01Tray.dmg
	dmgbuild -s scripts/dmg.py -D app=build/SCR01Tray.app "SCR01 Tray" build/SCR01Tray.dmg
	id=$$(codesign -dvv build/SCR01Tray.app 2>&1 | sed -n 's/^Authority=//p' | head -1); \
	if [ -n "$$id" ]; then codesign --timestamp --sign "$$id" build/SCR01Tray.dmg; fi

.PHONY: app dmg
