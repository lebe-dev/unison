# Devices and pairing

[Русский](devices.ru.md) | English

Unison trusts devices, not accounts. A paired device is stored with its public keys, a display
name, its platform, a role and the time it was last reachable. Everything else follows from that
record: an unknown device is refused during the connection handshake, before any data is exchanged.

## Roles

The role is chosen when a device is paired.

- **Personal** - the devices of one person. They share the clipboard, the history, the cached
  payloads and the group discovery key. Personal devices are introduced to each other, so pairing a
  new device with one of them is enough.
- **Friends** - devices of other people. A Friends device is paired explicitly with every device it
  works with and never learns the group key. It can offer you files, and every offer waits for your
  decision.

The role is enforced for every message that arrives, so a Friends device cannot read the history even
when it asks. The role of a device does not change later: to move a device to the other role, revoke
it and pair it again.

## Pairing

Two devices are paired from a pairing window. The window is open for three minutes, can be
extended, and is the only time a device accepts a pairing connection: outside it the pairing
listener does not exist.

**Short code.** Both devices open the window, one of them picks the other in the list of devices
that are open for pairing, and both screens show the same six digits and four emoji. The exchange
starts with a fresh key exchange, and the code is computed from it and from the identities of the
two certificates, so a device between the two gets a different code on each side and the users see
the difference. A request that names another identity than the certificate of its connection is
refused, and a window takes only a few connections per ten seconds: one connection is one try at
the code. A device is stored only after both users confirmed the code.

**QR code.** The window of one device also shows a code for the camera of the other one:

- The code carries the device ID, the fingerprint of the pairing certificate, a random one time
  token, the addresses of the pairing listener and the role to propose.
- The scanning device connects to one of the addresses and accepts only the certificate with the
  fingerprint of the code, so a device between the two cannot take part.
- It sends the token with a request signed by its identity keys. The showing device checks the
  token, the signature, the role and its own records, and then asks its user.
- The scanning device does not ask: reading the code is its confirmation.

The token belongs to one window, is accepted once and is replaced after a completed pairing. A
refused or failed exchange gives it back, and a closed window accepts no connection at all. The code
carries the token, so it appears on the screen of the device that owns the window and is never
written to a log.

The command line prints the code of its window next to the short code flow, and the Add device
screen of the app shows the same code. See [Command line](cli.md).

On Android pairing opens from the `Add device` button of the Devices screen, and the code can be
read by its Scan a code button or by the system
camera: the camera opens the `unison://pair` link in Unison, which asks once more and names the
role the other device will get. Any app or web page can open such a link, so a link never pairs on
its own. The scanning device has to reach one of the addresses in the code. When none answers, for example
on a Wi-Fi network that keeps its clients apart, the scan ends with an error instead of waiting. See
[Connection problems](#connection-problems).

The command line lists the devices that are open for pairing, one line per device, named by the
port of its window. A device has no name and no fingerprint before the pairing, and one device is
listed once even when it is reachable over IPv4 and IPv6.

Re-pairing a known device keeps the single record. A revoked device cannot reconnect on its own, and
joining again requires a new pairing exchange.

## Introduce devices through a trusted device

Two devices that are both paired with a third one can be introduced to each other without a pairing
window, without a QR code and without being in one network. A laptop that is paired with a phone and
with a desktop can introduce them: the phone and the desktop then become a pair of their own.

The three devices have to be online at the same time. The messages go over the two sessions that
already exist, so the exchange runs whether those sessions are on the local network or over the
relay. The device in the middle forwards the messages and learns nothing of the key the two devices
derive.

### Who can introduce

Any paired device can be the mediator, with the Personal or the Friends role. The role it has with
each of the two devices decides the role of the new pair:

| The mediator is | Personal to both devices | Friends to at least one |
|-----------------|--------------------------|-------------------------|
| The new pair is | Personal or Friends | Friends only |

The new pair gets the lower of the two roles, so an introduction never gives a device more than the
mediator has with either side. A Friends device cannot introduce two Personal devices, and no device
can turn a Friends connection into a Personal one through a mediator. The mediator checks the rule
before it sends an offer, and each of the two devices checks it again against its own record of the
mediator. A device that is not paired and a revoked device cannot take part.

### Confirmation

The mediator starts the exchange; the two devices only receive an offer. Both of them ask their
users, and nothing is stored until both users confirmed. The offer carries the name of the mediator,
the name, platform and short device ID of the other device, the role of the new pair and the
verification code; the app and the command line show all of it before the user decides.

The code is derived from the mediator, both device identities, the role and the identifier of the
exchange. A mediator that shows one device a different role than the other makes the two codes
differ. A different deadline or different keys fail the signatures instead. Compare the code between
the two people before either of them agrees. The name in the offer is what the mediator claims about
the other device; the device itself signs its own name when it joins, and that name replaces the
claim.

The exchange lasts three minutes. A refusal, a closed session with the mediator or the deadline ends
it on both sides, and nothing is written. A message that fails validation is dropped, and the
exchange then ends at its deadline. The ephemeral keys of the exchange live in memory only.

### A device that is already paired

A mediator can offer a device that is already in the list with the same role only while that device
is offline: the confirmation then replaces the connection keys of the pair, which is how a partly
finished exchange is repaired. Such an offer is marked as already paired. When the device is online,
the offer is refused, because the connection already works. A device that is in the list with the
other role is refused as well, since its role cannot change.

### Connections after the introduction

Both devices store the address hints of the other one and the rendezvous key of the new pair, then
try a connection at once, without waiting for the next discovery round:

- the address hints are signed by their owner, so the mediator cannot substitute them. Up to four IP
  addresses with a port are carried, and the receiver drops names, zones, unspecified, multicast and
  loopback addresses; loopback passes only when the session with the mediator itself runs over
  loopback;
- two Personal devices also find each other through the group discovery key, which they already
  share;
- two Friends devices need the search for Friends devices to run on both sides, as any Friends pair
  does. When you confirm a Friends introduction and allow the search, this device turns the search on
  for fifteen minutes as soon as the exchange completes. The search publishes a tag of every Friends
  pair of the device in the current network for those fifteen minutes, so the prompt names that cost
  before you agree;
- over the relay, the pair needs the same relay address and the same token on both devices. Personal
  devices of one group have them already; two Friends devices that use different relays or different
  tokens stay reachable only in one local network.

The exchange itself never carries the discovery key or the relay settings. A Friends device cannot
learn the group key or the relay token of a Personal device through an introduction.

### Entry points

The card of an online device in the desktop app has the action `Introduce to another device...`. It
opens a dialog to pick a second online device that supports the introduction, and the role is fixed
to Friends when either device is a Friends device. The dialog then shows the code and the progress
of the exchange, and it can cancel a running exchange. On Android the same action is on the page of a
device, where the running exchange is shown too, and an incoming offer appears on the `Requests`
screen.

An incoming offer appears on `Requests` and in the prompt window of the desktop app. The prompt and
the request show the name of the mediator, the name, platform and short device ID of the other
device, the role, the code, and the switch that turns the search for Friends devices on for fifteen
minutes. A device that is already paired and offline is marked before the confirmation. On Android
the offer also appears as a dialog while the app is open, and the switch for the search for Friends
devices is in `Settings`.

From the command line:

```sh
unison introduce <peer-a> <peer-b> [--role personal|friends]
unison introduce list
unison introduce accept <session> [--friends-discovery=true|false]
unison introduce decline <session>
```

The first form starts an exchange from this device and waits until both devices answered, printing
the code and each confirmation; an interrupt cancels the exchange. `introduce list` shows the
exchanges that wait with their direction, state, role, devices and code, and the session reference
of the other commands is a unique prefix of the session id. See [Command line](cli.md).

## Renaming

The names in the device list are local to the device that shows them. Renaming a paired device
changes how it is called here and nowhere else; the device keeps its own name:

```sh
unison devices rename <id> "Desk phone"
unison devices rename self "Workstation"
```

The second form renames this device. The new name is stored, and the paired devices learn it in the
handshake, so it takes a moment and a session with that device: the others show the old name until
they connect. Setting the name of this device in the settings of the app does the same.

## Manual addresses

Discovery is the usual way to find a device, but it can be unavailable: some networks block
multicast, and a program started from a terminal may not be allowed to announce itself. A paired
device can then be reached by an address that you enter:

```sh
unison status                        # prints the addresses of this device
unison devices address <id> <host:port>
```

The address is stored with the device, tried before the discovered and cached ones, and the command
waits a few seconds for the connection; the daemon keeps trying after that. It survives a restart,
so two devices are reachable again after both sides restarted. An IPv6 address is written in
brackets, for example `[fe80::1%en0]:47123`.

## Connection problems

When two devices cannot reach each other, the app says so in two levels: a short message in plain
words with what to try, and the technical information on request. The details are meant for a bug
report or for checking the network; they quote the daemon and are not translated.

- **Pairing.** An exchange that cannot reach the other device ends with "Could not reach the other
  device". The details list every address that was tried and why it failed.
- **Pairing window.** A window that has not seen any device for 30 seconds says "No devices found on
  this network yet". The details give the address the window listens on.
- **Paired devices.** macOS shows a device that is offline and did not answer on any of its known
  addresses at the last attempt as `Not reachable`, with the time it stopped answering and the
  failures per address behind a `Details` toggle. Android shows the state as a dot on the
  icon of the device: green while the device answers, red while it does not, grey while it is
  offline. The page of a device that does not answer, opened by a tap on it, shows the time and
  the failures. The activity list records the moment it stops
  answering. A device that answers and refuses the connection, or one without any known address,
  is not marked as unreachable.

A device that is turned off and a network that keeps its devices apart look the same from the other
side, so the message names both. The `Reconnect` button of the device asks the daemon to try every
known address at once instead of waiting for the next attempt. The daemon does the same by itself
when the addresses of its interfaces change, which is what a move to another Wi-Fi network looks
like. See [Troubleshooting](troubleshooting.md).

## Group discovery

The Personal devices of one person recognise each other by a tag in their local network
announcement. The tag is derived from a discovery key that only the group knows, so other devices
see an anonymous service. The key is created at the first pairing and shared with every new
Personal device.

The tag changes every ten minutes, and a device accepts the tags of the previous and the next ten
minutes, so clock differences do not matter. The announcement carries no name, device ID or role.

A device that has no discovery key, for example one whose store lost it, advertises without a tag.
Its paired devices still dial it while one of theirs is offline, and the handshake decides whether
the device is one of them.

## Searching for Friends devices

A Friends device never learns the group key, so it cannot use the announcement of the group. Two
Friends devices find each other only while both users turned the search on:

```sh
unison friends search
unison friends search --off
```

The search lasts fifteen minutes and ends by itself; asking for it again extends the running one. A
device that restarts keeps the search until it ends. The desktop app has the same switch in
Settings.

While the search runs, the device announces itself on a separate service and looks for the
announcements of the other devices. Both carry one tag per pair, derived from the rendezvous key
that only the two devices of the pair know. Nobody else can compute the tag or tell that the device
is online.

Turning the search off withdraws the announcement, stops the lookups and refuses new sessions with
Friends devices. A session that is already open stays until it ends.

The Android app has the same switch in `Settings`. While the search is off there, a Friends device
cannot open a session with Android: the pairing works and the device is listed, but nothing is
exchanged.

## Confirmation flags

A device can ask before it takes what another Personal device sends, instead of taking it at once.
The flags are separate for the clipboard and for files, and for each direction of a pair, so every
Personal device has four of them on its card (on Android, on the page that opens by a tap on the
device):

| Row | Clipboard | Files |
| --- | --- | --- |
| Here, from the device | this device asks before it applies a clipboard item of the device | this device asks before it accepts files from the device |
| On the device, from here | the device asks before it applies a clipboard item of this device | the device asks before it accepts files from this device |

A held clipboard item goes to the history, waiting for you, and is applied only when you say so;
see [Clipboard and history](clipboard.md#holding-items-until-you-apply-them). A held file offer
waits in `Requests` (`Inbox` on Android) exactly like the offer of a Friends device: nothing is downloaded until you
accept it, and it expires after ten minutes. Friends always ask, so their cards have no flags.

Either device of a pair can change any of the four flags. A flag belongs to the device that asks,
so a flag of the other device travels there as a signed request, and that device changes it itself;
it has to be online for that. After every change, and whenever a session opens, a device reports its
flags for the other one, so both cards show the same state.

A device decides who may change its own flags. Its card in the list of the other device has a switch
that allows that particular device to change them, and the settings have a switch that covers every
paired device. Both are on by default. A request from a device whose switch is off, or while the
switch for every device is off, changes nothing, and the sender sees the flags that still apply.

From the command line:

```sh
unison devices remote <id> on|off   # allow <id> to change the flags of this device
unison settings remote on|off       # the same for every paired device
```

Settings also have two default flags: ask before applying the clipboard of new devices, and ask
before accepting files from new devices. A Personal device you pair starts with these values on its
card, and from then on its own flags decide: changing a default later does not touch the devices
that are already paired, and a flag you set on a card always wins. The defaults stay on the device
and are not shown to the others.

When something waits for an answer, the app asks at once. The macOS app opens a small window above
the others with the buttons to apply or skip the item, or to accept or decline the files; `Later`
puts the window away until the next question. The Android app pops up a notification with the same
buttons and asks again in a dialog while it is open.

From the command line:

```sh
unison devices confirm self on                # clipboard default for new devices
unison devices confirm --files self on        # files default for new devices
unison devices confirm <id> on                # this device asks about the clipboard of <id>
unison devices confirm --files --peer <id> on # <id> asks about the files of this device
```

## Automatic clipboard updates

By default, a copy captured on one Personal device updates the clipboard of every other Personal
device. Each paired Personal device has a switch in its details, "Automatically update clipboard on
this device", that turns automatic updates from this device to that one off and on. It is on by
default, including for devices that were paired earlier, and belongs to the sending device, so you
can change it while the receiving device is offline. Other recipients and delivery in the reverse
direction keep their own settings.

From the command line, `unison devices` shows the preference in the `AUTO CLIP` column and with
`--json` in the `automaticClipboardUpdateEnabled` field. Change it for a Personal device with:

```sh
unison devices auto <id> on|off   # works while the device is offline
```

`devices auto` accepts a paired Personal device. It refuses `self`, an unknown device and a Friends
device. Friends devices do not have the switch.

When the switch is off, an item captured automatically on this device is not applied to the
clipboard of the receiving device. The item still goes to the shared history. On an online device
that supports history-only delivery, the allowed item appears in the history at once without
changing the clipboard and without an apply prompt. Its pause, network and trust rules still apply.
A recipient that is offline or runs an older version without support for history-only delivery
catches up through the normal history reconciliation on reconnect, where the item becomes
available without being written to the clipboard. The sender withholds the live announcement from
an older recipient, so the item is never applied there.

You can copy an item from the history on the receiving device whenever you need it; the normal
history copy behavior applies it to the clipboard. Re-enabling automatic updates affects subsequent
captures only, and items already delivered to the history are not applied retroactively.

The preference covers items captured automatically from the clipboard of the sending device,
including files copied to it. Explicit clipboard submissions and file transfers keep their normal
delivery and confirmation rules.

## Revocation

Revoking a device removes it from active connectivity and blocks automatic reconnection and stale
introductions:

- every connection to it is closed immediately;
- its address cache, its introduction and its relay rendezvous key are dropped;
- the transport refuses it during the handshake, so it cannot connect even with the right keys;
- adding it again requires a new explicit pairing (which can also assign a new role).

The revocation is signed by the device that revokes and carries the time it was signed. It spreads
over the sessions between Personal devices: a device that applies it cuts the revoked device off as
well. Any Personal device may revoke any device of the group. A revoked device disappears from the
device list of the others.

A device that is offline learns about the revocation only when it meets another Personal device.
Until then it does not know that it is cut off, but it also cannot connect: the other devices
refuse it.

Revoking a Personal device rotates the discovery key of the group. The new key spreads the same
way, and the revoked device no longer matches the tag of the group because it never receives the
new key. The previous key is still accepted for a transition period after a rotation, so devices
that have not received the new key yet can still be found during that time.

## Leaving the group

A device can revoke itself. This is the normal way to remove the app: the device sends the signed
revocation to the Personal devices it can reach and then forgets the group, that is its peers,
their introductions, the group key and the relay access. Devices that were offline keep their
records until they meet another Personal device, which brings them the revocation.

From the command line both cases are one command, and both ask for a confirmation first:

```sh
unison devices revoke <id>
unison devices revoke self
```
