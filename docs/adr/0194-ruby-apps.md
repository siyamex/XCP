# ADR-0194: Ruby (Rack) apps

- Status: accepted
- Date: 2026-12-27
- Feature: USR-APP-05 (P5)

## Context

Node.js and Python apps (ADR-0059) run as one systemd unit per app, as the account, on a loopback port that the domain proxies
to. Ruby apps fit the same model. Rack is the interface every Ruby web framework speaks, and puma is the usual server for it.

## Decision

- A third app kind, `ruby`. It has no mode. Its entry is a `.ru` rackup file in the app's folder (`config.ru` by default),
  checked like a Node.js start file: a clean relative path that cannot start with an option.
- Starting it runs `/usr/bin/bundle exec puma --bind tcp://127.0.0.1:<port> --environment production <file>` in the app's
  folder. The unit, slice, environment file and proxy are the ones Node.js and Python apps use.
- Install gems runs, as the account in its folder, `bundle config set --local path vendor/bundle`, `bundle config set --local
  without development:test` and `bundle install`, then `bundle exec puma --version` to show puma is there. Gems stay in the
  app's folder, so accounts share nothing.
- The app's Gemfile must list puma, because `bundle exec` runs only the Gemfile's gems. XCP does not edit the Gemfile.
- xcp-install adds `ruby`, `ruby-bundler`, `ruby-dev` and `build-essential` on Debian and Ubuntu. puma and nio4r build C code,
  so an account needs compiler access (ADM-SEC-09) when the admin restricts compilers.
- The apps page shows the server's Ruby version next to Node.js and Python. The agent's AppRuntimes answer has a `ruby` field.
- Migration 0110 rebuilds `web_apps` to allow the new kind in its CHECK.

## Consequences

- One Ruby, the distribution's. Choosing among versions (rbenv and similar) is not done, as for Node.js and Python.
- AlmaLinux and Rocky do not get the Ruby packages from xcp-install yet. They do not get Node.js either.
- An app with no gems installed restarts every few seconds until Install gems has run, as Node.js and Python apps do.
