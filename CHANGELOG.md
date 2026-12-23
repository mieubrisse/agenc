# Changelog

## [1.1.1](https://github.com/swade1987/agenc/compare/v1.1.0...v1.1.1) (2026-12-23)


### Bug Fixes

* **rex:** go to a tab on another Mac by its position ([#148](https://github.com/swade1987/agenc/issues/148)) ([b2f0a8e](https://github.com/swade1987/agenc/commit/b2f0a8e019b56be70b759734bef9b69362b47805))
* **server:** report a detach that could not ask the terminal ([#149](https://github.com/swade1987/agenc/issues/149)) ([9fe57c0](https://github.com/swade1987/agenc/commit/9fe57c0fa6ee4ec123eaf7c12a25261d97e7addd))

## [1.1.0](https://github.com/swade1987/agenc/compare/v1.0.1...v1.1.0) (2026-12-22)


### Features

* **server:** notice a scheduled cron firing that never launched ([#130](https://github.com/swade1987/agenc/issues/130)) ([0f73856](https://github.com/swade1987/agenc/commit/0f73856b46e0cefcc6acd76fa1cf7e9aabbd76fe))


### Bug Fixes

* **launchd:** report a cron load or unload that launchd refuses ([#134](https://github.com/swade1987/agenc/issues/134)) ([c3baeb9](https://github.com/swade1987/agenc/commit/c3baeb9950f49a8a26c943b1f2414ea09c4d2680))
* **rex:** find the pool session by its ID so a rename keeps it ([#132](https://github.com/swade1987/agenc/issues/132)) ([7131337](https://github.com/swade1987/agenc/commit/7131337d70fe69cf2221ab4284a672e20f01683c))
* **rex:** switch to the mission's tab from a second Mac ([#143](https://github.com/swade1987/agenc/issues/143)) ([d899c8e](https://github.com/swade1987/agenc/commit/d899c8edd121059c5945d99c39217620e730df85))
* **server:** end hung git commands in the library refresh and config auto-commit ([#138](https://github.com/swade1987/agenc/issues/138)) ([d79dd43](https://github.com/swade1987/agenc/commit/d79dd438a2d7cafdab11dd83052be1741f4fa1c9))
* **server:** keep a hung git command from stopping other writeable copies ([#137](https://github.com/swade1987/agenc/issues/137)) ([3e8da7b](https://github.com/swade1987/agenc/commit/3e8da7b276bc10caf74f76eae75a5d2c48987bf7))
* **server:** report a writeable copy whose fetch or sync loop has stopped ([#136](https://github.com/swade1987/agenc/issues/136)) ([444c710](https://github.com/swade1987/agenc/commit/444c7105b47a771e6d629e32bf3108186f0ebed3))
* **server:** report writeable-copy work that is not committed ([#135](https://github.com/swade1987/agenc/issues/135)) ([b86a266](https://github.com/swade1987/agenc/commit/b86a26643e4c8d06d2b2590bfa0ccbfbe6bf871d))
* **server:** say why detach does nothing in the pool session ([#144](https://github.com/swade1987/agenc/issues/144)) ([2aa1092](https://github.com/swade1987/agenc/commit/2aa1092e37d8ad734fd07fbc2b6286e7a0cebfe3))
* **server:** wait for a removed cron job to go before loading its new plist ([#133](https://github.com/swade1987/agenc/issues/133)) ([a7be565](https://github.com/swade1987/agenc/commit/a7be56509d54fac78936ba461c8b70c83d18a03c))

## [1.0.1](https://github.com/swade1987/agenc/compare/v1.0.0...v1.0.1) (2026-12-21)


### Bug Fixes

* **rex:** run AgenC keys from a second Mac on the session's own host ([#128](https://github.com/swade1987/agenc/issues/128)) ([8bb87f5](https://github.com/swade1987/agenc/commit/8bb87f5f50b0753cb41b176f6457d11ef191928f))
* **server:** never idle-stop a mission a person started ([#125](https://github.com/swade1987/agenc/issues/125)) ([32093bc](https://github.com/swade1987/agenc/commit/32093bcc16cdde728fa350210654d0304cde3d46))

## [1.0.0](https://github.com/swade1987/agenc/compare/v0.19.1...v1.0.0) (2026-12-18)


### Bug Fixes

* **stash:** refuse a stash ID that would leave the stash directory ([#117](https://github.com/swade1987/agenc/issues/117)) ([c4b6421](https://github.com/swade1987/agenc/commit/c4b642109b097dabccbbd75c839861a2444ce93e))


### Documentation

* put the Release-As footer in the squash message ([#121](https://github.com/swade1987/agenc/issues/121)) ([2f241ed](https://github.com/swade1987/agenc/commit/2f241edc519eea2634b72cb6e543bbb440560750))

## [0.19.1](https://github.com/swade1987/agenc/compare/v0.19.0...v0.19.1) (2026-12-18)


### Bug Fixes

* **rex:** give the mission name the whole first line in the mission picker ([#105](https://github.com/swade1987/agenc/issues/105)) ([bcb1283](https://github.com/swade1987/agenc/commit/bcb128307b9b9debfd6518a34cf983ee1a848746))
* **shellpath:** find the PATH marker after escape sequences rc files print ([#102](https://github.com/swade1987/agenc/issues/102)) ([7df3a66](https://github.com/swade1987/agenc/commit/7df3a666b68dec7b4d9c3f8cbd138fb2091a9bc3))

## [0.19.0](https://github.com/swade1987/agenc/compare/v0.18.0...v0.19.0) (2026-12-18)


### Features

* **rex:** switch to the mission's tab after Attach Mission ([#98](https://github.com/swade1987/agenc/issues/98)) ([e2c0298](https://github.com/swade1987/agenc/commit/e2c02986b99b89e4a5df15c06ecfe41021c7c7e2))
* **server:** take the daemon's PATH from the user's shell ([#88](https://github.com/swade1987/agenc/issues/88)) ([dd3b42a](https://github.com/swade1987/agenc/commit/dd3b42a52ebf388e7a6dea80690a68b57a04566e))


### Bug Fixes

* **build:** format-check with the pinned toolchain's gofmt ([#95](https://github.com/swade1987/agenc/issues/95)) ([0f12d1a](https://github.com/swade1987/agenc/commit/0f12d1abae9f186f71f7a6bfea58141a5fd4427a))
* **claude:** resolve the claude binary reliably and fail loudly when it is missing ([#99](https://github.com/swade1987/agenc/issues/99)) ([30e78ed](https://github.com/swade1987/agenc/commit/30e78ed0fbe6419e3c96e16ab5beb9f6f767dd03))
* **cron:** validate the repo before it becomes a command argument ([#100](https://github.com/swade1987/agenc/issues/100)) ([9728700](https://github.com/swade1987/agenc/commit/9728700f327ed999236928bf3ce2bf0b8da1f1ea))
* **repo:** clone repos atomically and stop a clone when its caller gives up ([#96](https://github.com/swade1987/agenc/issues/96)) ([38f4a2f](https://github.com/swade1987/agenc/commit/38f4a2fc2e7b722eba7dec14c5683d4faf9987cd))
* **rex:** switch to a new mission's tab after the palette creates it ([#91](https://github.com/swade1987/agenc/issues/91)) ([bc6838c](https://github.com/swade1987/agenc/commit/bc6838cb84593545f341e696ebe8d336dcbc90b4))

## [0.18.0](https://github.com/swade1987/agenc/compare/v0.17.0...v0.18.0) (2026-12-15)


### ⚠ BREAKING CHANGES

* **cli:** read send-keys stdin only with no keys or at - ([#84](https://github.com/swade1987/agenc/issues/84))

### Features

* **rex:** have agenc rex inject list the keys it takes over ([#70](https://github.com/swade1987/agenc/issues/70)) ([0ef1f40](https://github.com/swade1987/agenc/commit/0ef1f40bc19460e00ac4f63f37d4f713be0d4dbc))
* **rex:** label the mission's Claude block ([#85](https://github.com/swade1987/agenc/issues/85)) ([c485153](https://github.com/swade1987/agenc/commit/c485153c8ffb16dfaa02618348dac113ef2e3c3f))


### Bug Fixes

* **cli:** act on every mission ID given to mission stop, archive and rm ([#82](https://github.com/swade1987/agenc/issues/82)) ([7707ced](https://github.com/swade1987/agenc/commit/7707ced91ecb0b98bd72c09d8cb47bd8f36e796f))
* **cli:** let setup be skipped with AGENC_SKIP_SETUP and keep server stop from running it ([#74](https://github.com/swade1987/agenc/issues/74)) ([54adb75](https://github.com/swade1987/agenc/commit/54adb75655273ae91fbde50ea429ea06d09cc10c))
* **cli:** read send-keys stdin only with no keys or at - ([#84](https://github.com/swade1987/agenc/issues/84)) ([36d51cf](https://github.com/swade1987/agenc/commit/36d51cf21c7d8323edca8b7bddd9ccfd5e3f30b0))
* **hooks:** let the pre-commit hook read the index git is committing ([#80](https://github.com/swade1987/agenc/issues/80)) ([a19f5bd](https://github.com/swade1987/agenc/commit/a19f5bd3186e08cea2c6f26a6fc0d4f567aa5a49))
* **palette:** describe builtins in words true under tmux and Rex ([#69](https://github.com/swade1987/agenc/issues/69)) ([2b833fd](https://github.com/swade1987/agenc/commit/2b833fdfead102b0388598c8161c7e3078a3f0f4))
* **rex:** bound every rex CLI call with a 30-second deadline ([#68](https://github.com/swade1987/agenc/issues/68)) ([ac81586](https://github.com/swade1987/agenc/commit/ac8158699e3771dcf5b7c16aff5003da9923bd54))
* **rex:** open the user's EDITOR in Side Draft under Rex ([#81](https://github.com/swade1987/agenc/issues/81)) ([0dfc514](https://github.com/swade1987/agenc/commit/0dfc514922c8afc2843cab6cf111a73770a51aec))
* **rex:** raise a background palette command's early failure in Rex ([#79](https://github.com/swade1987/agenc/issues/79)) ([e9c3ed3](https://github.com/swade1987/agenc/commit/e9c3ed352dcfcd95515e5ed5d10b48e5093ba68d))
* **server:** sweep only servers that hold this directory's lock on server stop ([#76](https://github.com/swade1987/agenc/issues/76)) ([9c1b9fc](https://github.com/swade1987/agenc/commit/9c1b9fc79f1f11bcc41a19a7dcd1071fccacc9bb))

## [0.17.0](https://github.com/swade1987/agenc/compare/v0.16.0...v0.17.0) (2026-12-14)


### ⚠ BREAKING CHANGES

* remove agenc discord and the Join the Discord palette entry ([#59](https://github.com/swade1987/agenc/issues/59))

### Features

* remove agenc discord and the Join the Discord palette entry ([#59](https://github.com/swade1987/agenc/issues/59)) ([86e8bb2](https://github.com/swade1987/agenc/commit/86e8bb2a9d810b17b4d55c5257e71d83664ca5f0))


### Bug Fixes

* **deps:** bump github.com/go-git/go-git/v5 from 5.19.1 to 5.19.2 ([#48](https://github.com/swade1987/agenc/issues/48)) ([19e4630](https://github.com/swade1987/agenc/commit/19e46304e0b58f389fdec454c780b7c89a60f4a0))
* send feedback and agenc star to the fork, not upstream ([#50](https://github.com/swade1987/agenc/issues/50)) ([ea9be33](https://github.com/swade1987/agenc/commit/ea9be33d107353f2e2170788d5216a20a7224b89))

## Changelog
