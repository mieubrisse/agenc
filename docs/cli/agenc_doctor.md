## agenc doctor

Report how the server finds claude, and check configuration

### Synopsis

Report the facts needed to tell why a mission cannot find or run claude, as
the AgenC server sees them, then run a few local configuration checks.

Sections:
  AgenC CLI     the CLI's version
  AgenC server  the server's version (flagged when it differs from the CLI's),
                its effective shellPathMode, and where its PATH came from
  PATH          the server's PATH, one entry per line
  claude        where claude resolves, from which source (env, config, PATH
                or fallback), and what claude reports as its version (5-second limit)
  Checks        one OK or -- line per check

The server does the work; doctor never starts it. When the server is not
running or does not answer, doctor says so and shows how claude resolves from
this shell instead, which may differ from what the server would find.

Exits 1 when the server is unreachable, claude does not resolve or does not
run, or the server's version differs from the CLI's. The local configuration
checks that follow are advisory and do not change the exit code.

```
agenc doctor [flags]
```

### Options

```
  -h, --help   help for doctor
```

### SEE ALSO

* [agenc](agenc.md)	 - The AgenC — agent mission management CLI

