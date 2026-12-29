# unifi-emu

<p align="center">
  <img src="assets/logo.png" alt="unifi-emu — an emu holding a UniFi AP and a switch" width="280">
</p>

Fake UniFi devices that speak the real inform protocol and get adopted by a real
controller. It gives an integration test a deterministic fleet of APs, switches,
and gateways — controllable, reproducible, and without any hardware.

It is for developers whose software talks to a UniFi controller, or to UniFi
devices. To start, you need Docker and a controller to point it at.
[unifi-containers][containers] has ready-made ones, and
[oddparts.dev/unifi](https://oddparts.dev/unifi) shows how the pieces fit.

> **unifi-emu moved from `github.com/jamesbraid/unifi-emu`.** From 0.7.0 the
> module is `oddparts.dev/unifi-emu`, the image is `ghcr.io/oddparts/unifi-emu`
> and the herder action is `oddparts/unifi-emu/.github/actions/install-herder`.
> Releases up to 0.6.2 stay published under the old module path and
> `ghcr.io/jamesbraid/unifi-emu`.

## Why it exists

Anything that drives a UniFi controller — [go-unifi][go-unifi], the
[Terraform provider][tf], your own tooling — needs devices on that controller
that are genuinely connected and adoptable. Real hardware is slow and
non-deterministic. Seeding the controller's database doesn't work either: a
device injected that way shows up permanently disconnected, because the
controller derives connection state from a live inform heartbeat.

The only way in is the real path: a device that informs, gets adopted, and keeps
informing to stay connected. unifi-emu is that device, in software — a whole
fleet of them, deterministic and scriptable.

## What you get

- **A Go library** (`package emu`) — build a fleet and drive it: `New`, `Add`,
  `Start`, `State`, `WaitState`, `Stop`.
- **A model catalogue** (`package catalog`) — every model's identity and
  port, radio and outlet layout, importable on its own: `Profile`, `Models`,
  and the controller's capability-bit names in `catalog/capbits`.
- **A CLI** (`unifi-emu`) — run devices from flags, a fleet file, or a terse
  model list like `U7PRO,USM8P:2,UGW3`.
- **A container image** — `docker run` a fleet against a controller, and
  optionally have it adopt the fleet itself, so nothing outside needs an adopt
  client.
- **A herder** (`unifi-emu-herder`) — start a fleet as containers on a Docker
  network you already own, and read back their MACs, serials, and addresses as
  NDJSON on stdout. Go harnesses drive it with the `herder` package.

It covers the current UniFi AP, switch, and gateway lineup, adopts all the way to
connected against a real controller, and survives a controller-requested
firmware upgrade by faking the reboot.

## Quick start

Start a throwaway controller and give it an access point and a switch:

```sh
docker network create unifi
docker run -d --name controller --network unifi -p 127.0.0.1:8443:8443 \
  ghcr.io/oddparts/unifi-network:seeded
until [ "$(docker inspect -f '{{.State.Health.Status}}' controller)" = healthy ]; do sleep 5; done

docker run -d --name devices --network unifi \
  -e SIM_MODELS=U7PRO,USM8P \
  -e SIM_ADOPT=1 -e SIM_ADOPT_URL=https://controller:8443 \
  -e SIM_ADOPT_USERNAME=admin -e SIM_ADOPT_PASSWORD=unifi-containers-seeded \
  ghcr.io/oddparts/unifi-emu:latest -inform http://controller:8080/inform
until docker logs devices 2>&1 | grep 'devices connected'; do sleep 5; done
```

Both now show as connected at <https://localhost:8443>, user `admin`, password
`unifi-containers-seeded`. Remove everything with
`docker rm -fv controller devices && docker network rm unifi`.

Leave out the `SIM_ADOPT` lines to adopt the devices yourself, and `SIM_MODELS`
to get a default fleet.

From Go, use the library, or the herder to start devices as containers:

```sh
go get oddparts.dev/unifi-emu@latest
go install oddparts.dev/unifi-emu/cmd/unifi-emu-herder@latest
```

The [usage guide](docs/USAGE.md) covers self-adoption, keeping adoption across
restarts (`SIM_STATE_DIR`), running as a CI service, and the integration suite.

## The one rule

A device enters a controller **only** through the real inform and adoption
lifecycle — never by seeding the database. A database-injected device renders
permanently disconnected. The whole point is real, connected, adoptable devices.

## Documentation

- [Usage guide](docs/USAGE.md) — CLI flags, self-adoption settings, running as a
  CI service, and the integration suite.
- [Protocol spec](docs/PROTOCOL.md) — the wire-level UniFi device protocol
  (inform and L2 discovery), for reusing or porting it to other firmware.
- [Compatibility](docs/COMPATIBILITY.md) — what the `inform`, `discovery` and
  `herder` packages and the herder protocol promise, and which changes bump the minor
  version.
- [Design](docs/DESIGN.md) — architecture, and how it plugs into go-unifi and the
  Terraform provider.
- [Releasing](docs/RELEASING.md) — cutting a release of the library, the
  herder and the image.

## Projects using this

- [go-unifi][go-unifi] captures controller schemas and runs its integration
  tests with emulated devices adopted.
- [The Terraform provider][tf] runs its device acceptance tests against them.
- [ubitofu](https://github.com/oddparts/ubitofu) tests importing and applying
  device settings with them.

## License

MIT — see [LICENSE](LICENSE).

[containers]: https://github.com/oddparts/unifi-containers
[go-unifi]: https://github.com/oddparts/go-unifi
[tf]: https://github.com/oddparts/terraform-provider-unifi
