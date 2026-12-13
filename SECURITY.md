Security policy
===============

AgenC runs Claude Code sessions with your credentials, clones and pushes your repositories, and can inject secrets into those sessions. A security bug here can expose those credentials or let one piece of work reach further than it should.

Supported versions
------------------

Security fixes go into the next release. Older releases are not patched, so upgrade to the latest release to get a fix:

```
brew upgrade agenc
agenc server restart
```

For builds from `main`, report against the latest commit on `main`.

Reporting a vulnerability
-------------------------

Report vulnerabilities privately through GitHub's private vulnerability reporting: open the repository's **Security** tab and choose **Report a vulnerability**, or go straight to <https://github.com/swade1987/agenc/security/advisories/new>.

Never report a vulnerability in a public issue, pull request or discussion. A public report tells attackers about the problem before users have a fix.

A useful report includes:

- the AgenC version (`agenc version`), your operating system, and which terminal backend you use (`agenc config get terminalBackend`)
- what an attacker can do, and what they need first (for example, text in a repository a mission clones, or code already running as you)
- steps to reproduce, or a proof of concept

Leave real tokens, secrets and private repository names out of the report. Made-up values are enough to show the problem.

What happens next
-----------------

These are targets, not guarantees.

- Acknowledgement of your report within 3 business days.
- An initial assessment within 10 business days, saying whether the report is accepted as a vulnerability, how severe it is, and the planned next step.

Accepted reports are fixed in a new release and disclosed through a GitHub security advisory once the fix is available. You are credited in the advisory unless you ask not to be.

Scope
-----

In scope is anything in this repository that could:

- leak the long-lived token stored by `agenc token set`, or a secret resolved from `.claude/secrets.env`, to anywhere other than the Claude session it is meant for
- let a mission get around the restrictions AgenC puts on it, for example reading or changing another mission's workspace or the shared repo library
- let text that AgenC displays, such as a mission title, prompt or notification, inject control sequences or commands into tmux or Rex
- let someone other than you drive the AgenC server or a mission's wrapper
- commit or push to a repository you did not configure AgenC to sync

Out of scope:

- vulnerabilities in Claude Code, tmux, Rex, `gh`, `fzf` or the AI model itself; report those to their vendors
- an AI model following instructions it reads in a repository, a web page or another mission's output; AgenC cannot stop a model from obeying what it reads
- another process running as you reading `~/.agenc` (or your `AGENC_DIRPATH`); the operating system trusts processes running as the same user
- what Claude does with the permissions you grant it in your own Claude Code settings

This fork's code is reported here. A vulnerability that also exists in upstream [mieubrisse/agenc](https://github.com/mieubrisse/agenc) should be reported to upstream as well.
