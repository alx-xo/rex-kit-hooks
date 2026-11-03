# 🦖 🤝 🤖 Rex session naming for Kit

Have [Kit](https://kitagent.dev/) name your [Rex](https://www.superlogical.com/)
session after the current task.

## Install

Requires macOS or Linux, Rex, Kit, and [mise](https://mise.jdx.dev/).

Ask Kit to install this repository, or clone it and run from the checkout:

```sh
mise trust
mise install
mise exec -- ./install.sh
```

Installation updates your global Kit hooks, backing up existing configuration
and preserving other hooks.

**Start a new Kit session from Rex after installing.**

## Update

From the checkout:

```sh
git pull
mise install
mise exec -- ./install.sh
```

## Uninstall

```sh
~/.local/share/rex-kit-hook/rex-kit-hook uninstall
```
