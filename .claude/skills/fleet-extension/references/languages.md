# Which language

osquery talks to extensions over a socket using [Thrift](https://osquery.readthedocs.io/en/stable/development/osquery-sdk/), so any language with Thrift support works. Three have an SDK worth using.

**Use Go unless you have a specific reason not to. If the table is meant for fleetd, it has to be Go**, because fleetd compiles its tables in.

| | Go ([osquery-go](https://github.com/osquery/osquery-go)) | C++ (osquery SDK) | Python ([osquery-python](https://github.com/osquery/osquery-python)) |
|---|---|---|---|
| Can become a fleetd table | Yes | No, rewrite it | No, rewrite it |
| Ships as | One static binary | One binary | A script and an interpreter, or a large frozen binary |
| Build | `go build`, cross-compiles from any OS | Inside osquery's CMake tree, on each target OS | PyInstaller or similar, on each target OS |
| Memory per host | About 10–20 MB | Lowest | Highest |
| Calling OS APIs | `golang.org/x/sys`, or cgo | Best: direct, plus osquery's own helpers | `ctypes` |
| Worst failure mode | A panic ends the process | A crash or memory bug, as root | A missing or changed interpreter |
| Fleet's position | Recommended, used by fleetd | Supported | Not recommended |

## Go

- `CGO_ENABLED=0` gives a static binary that runs on any Linux distribution, old or new. You need cgo only for macOS frameworks, and then you have to build on a Mac.
- Build macOS for both architectures and join them with `lipo`. The template's `Makefile` does this.
- osquery-go doesn't recover panics. The template does.

## C++

Choose it when you need an API that only osquery's helpers cover well, or when you plan to contribute the table to osquery itself. If every osquery user would want the table, [osquery](https://github.com/osquery/osquery/blob/master/CONTRIBUTING.md) may be a better home than fleetd, and a core table reaches Fleet users as well. The cost is the build: the extension goes in osquery's source tree under `external/extension_<name>/` and is compiled with osquery's toolchain, for each platform.

## Python

Fine for a prototype on your own machine. For a deployment:

- macOS has no Python, and the `python3` on a Linux host changes with the distribution. Package an interpreter with the extension.
- Don't run a script with `#!/usr/bin/env python3`: that's a `$PATH` lookup as root, and it imports from places users can write to.
- osquery loads files by extension (`.ext`), and runs them directly, so on Windows it has to be a real executable.
- The library gets few updates. Check that it works with your Python version first.

## Something else

Rust, Swift, and Node.js have community Thrift bindings. Whatever you use has to accept `--socket`, `--timeout`, `--interval`, and `--verbose`, register through the extension manager, answer pings, and exit when osquery goes away. If the only reason is "that's what the existing script is written in", have a small Go extension parse the script's output or, better, port the logic.
