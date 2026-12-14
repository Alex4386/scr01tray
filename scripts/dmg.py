# dmgbuild's settings for the disk image (make dmg): the app beside a link to Applications.
#   dmgbuild -s scripts/dmg.py -D app=build/SCR01Tray.app -D background=build/dmg-background.tiff "SCR01 Tray" build/SCR01Tray.dmg
import os.path

app = defines["app"]
files = [app]
symlinks = {"Applications": "/Applications"}
icon = os.path.join(app, "Contents/Resources/AppIcon.icns")
# LZFSE: smaller than zlib, and every macOS the app runs on (14+) opens it.
format = "ULFO"
# The size scripts/dmg-background.svg is drawn at; its arrow runs between the two icons below.
window_rect = ((200, 200), (540, 320))
background = defines["background"]
icon_size = 128
icon_locations = {os.path.basename(app): (140, 140), "Applications": (400, 140)}
