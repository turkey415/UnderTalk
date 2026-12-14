# UnderTalk

Chat, voice and screen sharing, with remote control by permission, over your own private [Headscale](https://github.com/juanfont/headscale) network. Nothing goes through a chat company's servers. Companion to [UnderTail](https://github.com/turkey415/UnderTail), which makes the join keys.

> **Status:** early prototype.

## Use it

1. Run `undertalk.exe` (Windows) or `undertalk-linux`. The window opens in your browser. Chrome, Edge and Firefox work; to let others control your PC, share from Chrome or Edge, because Firefox doesn't say whether you shared a whole screen.
2. Enter a name and press **Ask to join**. The server address is filled in.
3. The admin presses Approve in UnderTail (Approvals page) after comparing the check code. You get in by yourself, as long as UnderTalk is open.

With a join key made in UnderTail, open "I have a join key" instead; there is no approval step. The key is not saved.

Asking needs UnderTail 0.3 reachable at `<server>/undertail/join` (see its install guide). Without it, UnderTalk shows a registration code to send to the admin, who pastes it into the Approvals page.

Closing the UnderTalk program quits it. Closing just the window leaves voice, ends any share and ends any remote control.

## Lock the network down first

**Without an access policy, Headscale lets every node reach every other node.** A join key also works in the ordinary Tailscale client, so anyone with one could reach your other machines. Before inviting people, either run a separate Headscale just for UnderTalk, or use a policy that limits chat nodes to each other on port 7447 (TCP and UDP).

## How it works

- The app is one Go program with Tailscale's `tsnet` built in. It doesn't change the PC's network settings or need admin rights. Log upload to Tailscale is turned off.
- **Text:** every message is signed by its author and kept by everyone. Someone who was offline gets missed messages from whoever is online.
- **Voice:** Opus, sent directly to each person in the room (up to 8 others).
- **Screens and cameras:** open by themselves for everyone online, up to 6 at once; anyone can hide one. While you share, a small preview shows what others see and who is watching. VP8, one stream per viewer, so upload grows with viewers. If a viewer falls behind, the picture skips ahead and quality drops for a while.
- **Remote control:** whole-screen shares only. The sharer approves each request. Permission is checked on the sharer's PC and ends on "Take back control", when the share stops, or when either side disconnects. Held keys are then released.
  - Windows: can't control programs running as administrator, or UAC prompts. With several monitors of the same size it refuses, because it can't tell which one is shared.
  - Linux: uses the desktop's remote-control portal, which shows its own prompt. Pick the same screen you are sharing.
  - macOS: not supported yet.

## Not there yet

Sound from a shared screen, mouse capture for first-person games, an always-on node to hold messages when nobody is online, hardware video encoding, phones, and finding people on a LAN with no Headscale.

## Artwork

The scene and emblem were generated with ElevenLabs (GPT Image). Headings use Oxanium (SIL Open Font License, see `web/oxanium-LICENSE.txt`). `rsrc_windows_amd64.syso` puts `art/undertalk.ico` in the Windows program.

## Develop

```sh
go build .
(cd e2e && npm i) && go test -v .   # needs Chrome and Node; the access test also needs ../undertail
```

`FIREFOX=1` puts one of the three people on Firefox. The end-to-end test runs three windows over a local network with a fake mic and screen. Remote input goes to a recorder, never to the real desktop.
