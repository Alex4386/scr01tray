# Text messages

SCR01 Tray reads and sends SMS through the companion app on the SCR01. The companion does this as the SCR01's SMS app.

## Turning it on

Stock SCR01 firmware says it can't do SMS, so no app can be the SMS app. There are two ways.

With root (KernelSU), in the companion app or in SCR01 Tray's companion settings:

1. Turn on **Enable SMS (root)**. It is off by default.
2. Confirm. The SCR01's phone service restarts once. Hotspot data pauses for about 20 seconds.
3. Wait until the companion screen says "SMS app: SCR01 Tray Companion".

Without root, the companion screen shows **Set as Default SMS App** only when Android offers the SMS role. Android's own dialog asks first.

## What Enable SMS changes

Only while the setting is on, and only while no call is going on:

- Grants the companion the SMS permissions it lacks.
- Uses the SMS variant of the companion's voice overlay. It adds `config_sms_capable` to the two voice settings the call overlay already sets. Like the call overlay, it is a bind mount, so a reboot drops it; the companion puts it back after boot.
- Restarts the phone service (`com.android.phone`) and Android's permission controller, so they read the new setting. The SCR01 itself never reboots.
- Turns on SMS over IMS (`smsip`) in Samsung's IMS settings, then restarts the IMS service.
- Makes the companion the SMS app. The previous SMS app is saved first.

What the companion changed is kept in `/data/adb/scr01_voice/sms/`.

## Turning it off

Turn off **Enable SMS (root)**. The companion undoes its changes in this order:

1. SMS over IMS goes back to how it was, if the companion changed it.
2. The SMS role goes back to the previous app, or to no app.
3. The permissions the companion granted are taken back.
4. The overlay goes back to voice only, and the phone service restarts once.

The companion may restart during these steps. It carries on where it stopped.

Messages already stored stay in Android's SMS database.

## Not in this version

- MMS: the companion stores that an MMS came in, but does not download it. The carrier keeps it until it expires.
- Group messages, attachments, deleting messages.
