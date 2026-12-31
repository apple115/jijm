# iOS Profile Probe

Tiny throwaway Xcode app (bundle id `dev.jijm.mobile`, personal team
`9B69MW5HW5`, automatic signing) whose only job is to make Xcode create or
refresh the installed provisioning profile.

Why it exists: local builds sign with `mygo`, which only *picks* an
already-installed profile — it never creates one. A personal-team profile
lists only registered devices and expires after 7 days, so installing a
fresh iPhone/iPad (or after expiry) fails with
`This provisioning profile cannot be installed on this device` (0xe8008012)
until Xcode registers the device. Building this probe once for the target
device does that; the regenerated profile then lists *all* registered
devices, so the other device keeps working.

`scripts/install-ios-device.sh` runs this automatically when the target
device's UDID is missing from every installed profile. Manual use:

```sh
xcodebuild -project tools/ios-profile-probe/JijmProfileProbe.xcodeproj \
  -scheme JijmProfileProbe -configuration Debug \
  -destination 'platform=iOS,id=<UDID>' \
  -allowProvisioningUpdates build CODE_SIGN_STYLE=Automatic
```

Requires Xcode signed in to the team Apple ID (Xcode > Settings >
Accounts). This project is never shipped; do not install its app.
