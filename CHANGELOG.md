# Changelog

## [0.22.1](https://github.com/Lullabot/sandbar/compare/v0.22.0...v0.22.1) (2027-01-01)


### Bug Fixes

* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to fa93e24 ([#486](https://github.com/Lullabot/sandbar/issues/486)) ([389605e](https://github.com/Lullabot/sandbar/commit/389605ea5ea052fa8f4e0c8a2bed1f0664b37106))
* **deps:** update module charm.land/bubbletea/v2 to v2.4.2 ([#492](https://github.com/Lullabot/sandbar/issues/492)) ([87339e9](https://github.com/Lullabot/sandbar/commit/87339e9fa2429a9b6e1e43db32bd4c68bb724d2b))
* **deps:** update module charm.land/lipgloss/v2 to v2.1.2 ([#493](https://github.com/Lullabot/sandbar/issues/493)) ([e8c6c02](https://github.com/Lullabot/sandbar/commit/e8c6c02715a0c571224b233af3a3fa6d5b6a6724))
* **deps:** update module github.com/charmbracelet/x/ansi to v0.12.2 ([#487](https://github.com/Lullabot/sandbar/issues/487)) ([ea5d573](https://github.com/Lullabot/sandbar/commit/ea5d5737a55852df37dd8828bc8df2671ad7cedd))
* **deps:** update module github.com/charmbracelet/x/ansi to v0.12.3 ([#491](https://github.com/Lullabot/sandbar/issues/491)) ([9988620](https://github.com/Lullabot/sandbar/commit/9988620fe8feaa805a59ab1794f7c04d8ee8b9c6))
* **deps:** update module github.com/charmbracelet/x/ansi to v0.12.4 ([#494](https://github.com/Lullabot/sandbar/issues/494)) ([225c561](https://github.com/Lullabot/sandbar/commit/225c561bbbe635fc283f4a828921abf76e30e068))

## [0.22.0](https://github.com/Lullabot/sandbar/compare/v0.21.1...v0.22.0) (2026-12-23)


### Features

* clone from GitHub Enterprise with a token ([#476](https://github.com/Lullabot/sandbar/issues/476)) ([e3c84f4](https://github.com/Lullabot/sandbar/commit/e3c84f4d2aac96cf30ed272ecf91e9ffa1f12eda))
* compile PR code for ease of testing ([#484](https://github.com/Lullabot/sandbar/issues/484)) ([591b848](https://github.com/Lullabot/sandbar/commit/591b8482475deff5f35f33e070a0cdcca858417c))
* **land:** open pull requests on GitHub Enterprise ([#477](https://github.com/Lullabot/sandbar/issues/477)) ([0394e71](https://github.com/Lullabot/sandbar/commit/0394e710452706f8b97b7d3fa11284587fd5803b))


### Bug Fixes

* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to 67644ee ([#479](https://github.com/Lullabot/sandbar/issues/479)) ([818073e](https://github.com/Lullabot/sandbar/commit/818073e19d321871c26123f0b5b2a79037e4f873))
* **deps:** update module charm.land/bubbletea/v2 to v2.3.0 ([#465](https://github.com/Lullabot/sandbar/issues/465)) ([0c4b684](https://github.com/Lullabot/sandbar/commit/0c4b684c654e21d9c09139bdaf16532ccf533ff6))
* **deps:** update module charm.land/bubbletea/v2 to v2.4.1 ([#478](https://github.com/Lullabot/sandbar/issues/478)) ([a22ec0e](https://github.com/Lullabot/sandbar/commit/a22ec0e5d5074887ffea322e0775b45e4fcc8041))
* **deps:** update module github.com/charmbracelet/x/ansi to v0.12.1 ([#472](https://github.com/Lullabot/sandbar/issues/472)) ([b9ecc24](https://github.com/Lullabot/sandbar/commit/b9ecc24754006da2d6ef30c27b061ee743b1fe89))
* **deps:** update module golang.org/x/sys to v0.51.0 ([#453](https://github.com/Lullabot/sandbar/issues/453)) ([bb09d38](https://github.com/Lullabot/sandbar/commit/bb09d383a7acafffeff09462d6fa7cd2a1833868))
* **land:** refuse a checkout remote that points gh at another host ([#474](https://github.com/Lullabot/sandbar/issues/474)) ([21d470f](https://github.com/Lullabot/sandbar/commit/21d470f1e284dbf392f4a2b28f135ff962932cf6))
* **proxmox:** load the guest's token when pushing from Landing ([#475](https://github.com/Lullabot/sandbar/issues/475)) ([86b60b3](https://github.com/Lullabot/sandbar/commit/86b60b32c6d7bb2f8af46dabfbd17f3d5b3d09da))

## [0.21.1](https://github.com/Lullabot/sandbar/compare/v0.21.0...v0.21.1) (2026-12-09)


### Bug Fixes

* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to 4cc49e8 ([#452](https://github.com/Lullabot/sandbar/issues/452)) ([90ad6cc](https://github.com/Lullabot/sandbar/commit/90ad6cc912504fcbc2893594fdf36b00c33eb529))
* **reset:** say a reset can shrink a disk, down to the 20GiB floor ([#425](https://github.com/Lullabot/sandbar/issues/425)) ([53b335b](https://github.com/Lullabot/sandbar/commit/53b335bbca377936095e42e69fd8b6603571bf61))
* **template:** describe template list STATUS as a base image check ([#444](https://github.com/Lullabot/sandbar/issues/444)) ([7a42ecc](https://github.com/Lullabot/sandbar/commit/7a42eccccce39797e1581e314cacfb94bd7d2a3c))
* **ui:** offer reset on a VM known only by its provenance marker ([#442](https://github.com/Lullabot/sandbar/issues/442)) ([de2b52d](https://github.com/Lullabot/sandbar/commit/de2b52dc945462102607cc890aac56a09bef185c))

## [0.21.0](https://github.com/Lullabot/sandbar/compare/v0.20.0...v0.21.0) (2026-12-01)


### Features

* **baseimage:** update base-image-2026.12.01.061136 ([#422](https://github.com/Lullabot/sandbar/issues/422)) ([7155aa0](https://github.com/Lullabot/sandbar/commit/7155aa0b354674456e16a535b8a2fb258483394e))
* **claude-code:** name new sessions after their task ([#413](https://github.com/Lullabot/sandbar/issues/413)) ([0568ab3](https://github.com/Lullabot/sandbar/commit/0568ab354b9d7214317de99d91fa06ac039cb8b6))
* **cli:** read the clone token from a file or stdin ([#400](https://github.com/Lullabot/sandbar/issues/400)) ([6fb260d](https://github.com/Lullabot/sandbar/commit/6fb260d751b57bb789a4802b4212716563919600))
* **proxmox:** default new VMs to start at boot only if running ([#412](https://github.com/Lullabot/sandbar/issues/412)) ([7f9e94f](https://github.com/Lullabot/sandbar/commit/7f9e94fa908b02a6516cf762781ca18a5456ccbd))


### Bug Fixes

* **checkouts:** refuse to save over an unreadable registry file ([#402](https://github.com/Lullabot/sandbar/issues/402)) ([614e761](https://github.com/Lullabot/sandbar/commit/614e761954c0a960036c8cb3df50314aa3fb35d7))
* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to 8aab43e ([#393](https://github.com/Lullabot/sandbar/issues/393)) ([cc3e7c4](https://github.com/Lullabot/sandbar/commit/cc3e7c43b6ee7f6ab7a767f11a3b787bf25c40a3))
* **deps:** update module charm.land/bubbletea/v2 to v2.1.3 ([#407](https://github.com/Lullabot/sandbar/issues/407)) ([bae5d67](https://github.com/Lullabot/sandbar/commit/bae5d67391bca88766e808dca99c9aa3b7d91c7e))
* **deps:** update module charm.land/bubbletea/v2 to v2.2.0 ([#409](https://github.com/Lullabot/sandbar/issues/409)) ([d5b3e4a](https://github.com/Lullabot/sandbar/commit/d5b3e4a26b99cd57afef1ea5967e3eea31b07633))
* **drupalorg:** require ISSUE with publish --yes and warn on module mismatch ([#415](https://github.com/Lullabot/sandbar/issues/415)) ([61ea1b8](https://github.com/Lullabot/sandbar/commit/61ea1b8555acd487a45012a66ca681099b7944d0))
* **provision:** never clean up a VM another create made ([#403](https://github.com/Lullabot/sandbar/issues/403)) ([fddc164](https://github.com/Lullabot/sandbar/commit/fddc164c13f0a59e27c207a4c6ad17c3a8c9bea1))
* **provision:** never remove a directory outside the Lima home ([#401](https://github.com/Lullabot/sandbar/issues/401)) ([e1be2be](https://github.com/Lullabot/sandbar/commit/e1be2be2d987103cf8de1d2aca6f1eff1b76db73))
* **provision:** treat a failed status query as unknown, not absent ([#404](https://github.com/Lullabot/sandbar/issues/404)) ([2d086a5](https://github.com/Lullabot/sandbar/commit/2d086a5993f55d4f5cad2943adaaf484e7f13586))
* **proxmox:** pin each guest's SSH host key ([#417](https://github.com/Lullabot/sandbar/issues/417)) ([eb32ff5](https://github.com/Lullabot/sandbar/commit/eb32ff597008c0aeee02226e9ac91e806af0e7f4))
* **proxmox:** read the base template's version from the template itself ([#414](https://github.com/Lullabot/sandbar/issues/414)) ([7dcbd15](https://github.com/Lullabot/sandbar/commit/7dcbd15c02ed425806f4fa8d0c26e3cd84eee4c4))
* **proxmox:** write the current SSH public key on every clone ([#405](https://github.com/Lullabot/sandbar/issues/405)) ([a18ed8a](https://github.com/Lullabot/sandbar/commit/a18ed8a40d822ef348f53e9bdd901b8cd2354725))
* **reset:** rebuild a marker-only VM from its marker's config ([#399](https://github.com/Lullabot/sandbar/issues/399)) ([9440058](https://github.com/Lullabot/sandbar/commit/94400581a815dfa31fb9c13d29f146e421ab429b))
* **sshx:** deny agent, X11 and port forwarding on guest connections ([#416](https://github.com/Lullabot/sandbar/issues/416)) ([f2607de](https://github.com/Lullabot/sandbar/commit/f2607dee5bcdf8dedd1c51a266004c721f0c4db0))
* **ui:** bound a run's retained log and stop re-wrapping it per chunk ([#418](https://github.com/Lullabot/sandbar/issues/418)) ([6e08a96](https://github.com/Lullabot/sandbar/commit/6e08a960e71907c130f25556ac1fe76f83d94c14))
* **ui:** escape guest-chosen text before drawing it in the terminal ([#420](https://github.com/Lullabot/sandbar/issues/420)) ([9f5dd5d](https://github.com/Lullabot/sandbar/commit/9f5dd5d8899d87b9d1431663f114c96c1d5fbe84))

## [0.20.0](https://github.com/Lullabot/sandbar/compare/v0.19.1...v0.20.0) (2026-11-24)


### Features

* **proxmox:** optionally restore only running VMs at host boot ([#389](https://github.com/Lullabot/sandbar/issues/389)) ([9b901c7](https://github.com/Lullabot/sandbar/commit/9b901c72961c70b44916764bb5204b371fcaab53))
* **ui:** delete the last word of the board search with ctrl+w ([#373](https://github.com/Lullabot/sandbar/issues/373)) ([6408844](https://github.com/Lullabot/sandbar/commit/6408844253dae8c6f9cbd5ffe4fde9c02e6a0a70))
* **ui:** toggle the board between alphabetical and running-first order ([#371](https://github.com/Lullabot/sandbar/issues/371)) ([b4e132f](https://github.com/Lullabot/sandbar/commit/b4e132ff7efab490d22e7b8de09b3e5a8c3588a0))


### Bug Fixes

* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to ee8f503 ([#382](https://github.com/Lullabot/sandbar/issues/382)) ([9d6f7fe](https://github.com/Lullabot/sandbar/commit/9d6f7fe9650796047f46bf5fa6dc24824092ae54))
* **deps:** update module charm.land/bubbles/v2 to v2.2.2 ([#386](https://github.com/Lullabot/sandbar/issues/386)) ([91851b5](https://github.com/Lullabot/sandbar/commit/91851b51097700cce1a5804356c3033a87301f2f))
* **deps:** update module charm.land/bubbletea/v2 to v2.1.2 ([#381](https://github.com/Lullabot/sandbar/issues/381)) ([6ac3edf](https://github.com/Lullabot/sandbar/commit/6ac3edf792c2b3642f7ef989427ee70dc8211169))
* **deps:** update module charm.land/lipgloss/v2 to v2.1.1 ([#374](https://github.com/Lullabot/sandbar/issues/374)) ([c1f9cab](https://github.com/Lullabot/sandbar/commit/c1f9cab223aeecc9e294d77a91b848d57b12bc49))
* **deps:** update module github.com/charmbracelet/x/ansi to v0.11.10 ([#383](https://github.com/Lullabot/sandbar/issues/383)) ([2bb204a](https://github.com/Lullabot/sandbar/commit/2bb204a08866ad376c9b081445d34027eb713f4e))
* **provision:** renew the guest ssh login so the first shell has docker ([#392](https://github.com/Lullabot/sandbar/issues/392)) ([2e06c00](https://github.com/Lullabot/sandbar/commit/2e06c000e7f4c8a81541ca083262a0597174f7e9)), closes [#390](https://github.com/Lullabot/sandbar/issues/390)
* **ui:** open the board on the first VM, not the new-VM tile ([#370](https://github.com/Lullabot/sandbar/issues/370)) ([d0f63f4](https://github.com/Lullabot/sandbar/commit/d0f63f4821b0e6ccbd0e68a4063a15cfc4b0ff80))

## [0.19.1](https://github.com/Lullabot/sandbar/compare/v0.19.0...v0.19.1) (2026-11-17)


### Bug Fixes

* **checkouts:** lock and re-read the checkout registry before saving ([#367](https://github.com/Lullabot/sandbar/issues/367)) ([8c65b9f](https://github.com/Lullabot/sandbar/commit/8c65b9f1679ab151d9960f01de73be462c544856))
* **provider:** bound captured guest reads held open by an ssh child ([#368](https://github.com/Lullabot/sandbar/issues/368)) ([79dd8e1](https://github.com/Lullabot/sandbar/commit/79dd8e16edc6ff309fb39fc14f55c8d5a415de3f))
* **proxmox:** apply the requested CPU and memory to cloned VMs ([#365](https://github.com/Lullabot/sandbar/issues/365)) ([7398665](https://github.com/Lullabot/sandbar/commit/7398665fcae9cc70bf27b47950b51215f98c00c6))
* **secrets:** give each scope its own git credential file ([#364](https://github.com/Lullabot/sandbar/issues/364)) ([98bbfee](https://github.com/Lullabot/sandbar/commit/98bbfeea6c2b901e24b522581158e5a8416c41d3))
* **state:** refuse to save over a state file this build cannot read ([#366](https://github.com/Lullabot/sandbar/issues/366)) ([b191499](https://github.com/Lullabot/sandbar/commit/b191499c653671a8574ce6e0b199472a5b29daf5))

## [0.19.0](https://github.com/Lullabot/sandbar/compare/v0.18.0...v0.19.0) (2026-11-17)


### Features

* **keepawake:** keep the workstation out of idle sleep during builds ([#346](https://github.com/Lullabot/sandbar/issues/346)) ([d75a976](https://github.com/Lullabot/sandbar/commit/d75a976ab4b24f1482fb816215c7c7f90aaced43))
* **reset:** choose which coding agents a reset installs ([#361](https://github.com/Lullabot/sandbar/issues/361)) ([a4fcbba](https://github.com/Lullabot/sandbar/commit/a4fcbba1f54fe60a4c235a125e9291ddf34271a6))
* **reset:** finish --from-backup without --profile or a manual delete ([#344](https://github.com/Lullabot/sandbar/issues/344)) ([2859930](https://github.com/Lullabot/sandbar/commit/2859930fd30efba5732453603fd4a127b948bd12))
* **reset:** wait out a dropped SSH connection instead of failing ([#345](https://github.com/Lullabot/sandbar/issues/345)) ([b0454a5](https://github.com/Lullabot/sandbar/commit/b0454a5e21371c04fe7e30e012f89a1cbfd44349))


### Bug Fixes

* **deps:** update module charm.land/lipgloss/v2 to v2.1.0 ([#352](https://github.com/Lullabot/sandbar/issues/352)) ([c27527a](https://github.com/Lullabot/sandbar/commit/c27527ade5bb301853a9adb16078cb837df48372))
* **deps:** update module github.com/ebitengine/purego to v0.11.3 ([#350](https://github.com/Lullabot/sandbar/issues/350)) ([5beac3b](https://github.com/Lullabot/sandbar/commit/5beac3bbd71056f704de7ee163a1c2bb8dd6e7c6))
* **proxmox:** bound the TUI's request load on a PVE node ([#348](https://github.com/Lullabot/sandbar/issues/348)) ([0bb1989](https://github.com/Lullabot/sandbar/commit/0bb1989b616c2d2791fa2a987545a3700be95cee))
* **proxmox:** show real up/last-used times on Proxmox tiles ([#351](https://github.com/Lullabot/sandbar/issues/351)) ([c07ecdb](https://github.com/Lullabot/sandbar/commit/c07ecdb13a4ebb367d8ebeb38fa19a25a0261ad9))
* **reset:** mark a reset's replacement in flight and fix resume finalize ([#343](https://github.com/Lullabot/sandbar/issues/343)) ([3cdd937](https://github.com/Lullabot/sandbar/commit/3cdd937e1c3ea4cac40777b85d12bba1c1931952))
* **ui:** stop board probes flooding guests after the workstation sleeps ([#360](https://github.com/Lullabot/sandbar/issues/360)) ([bc57ee4](https://github.com/Lullabot/sandbar/commit/bc57ee457cb9d01c46fa5f8eb78cf7ca2a10f25f))

## [0.18.0](https://github.com/Lullabot/sandbar/compare/v0.17.0...v0.18.0) (2026-11-09)


### Features

* **claude:** add new-session skill for starting Remote Control sessions ([#322](https://github.com/Lullabot/sandbar/issues/322)) ([0169c35](https://github.com/Lullabot/sandbar/commit/0169c35993d0ce5f1ec8ab27939de5b229d6f4f7))
* **claude:** provision the new-session skill into Claude VMs ([#335](https://github.com/Lullabot/sandbar/issues/335)) ([97b15a5](https://github.com/Lullabot/sandbar/commit/97b15a58628f70f47be48342324eb474990dee35))


### Bug Fixes

* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to 27ecf3e ([#324](https://github.com/Lullabot/sandbar/issues/324)) ([618dbf1](https://github.com/Lullabot/sandbar/commit/618dbf1d77a62d3d914c0c84d47973dd54c3781e))
* **deps:** update module golang.org/x/sys to v0.50.0 ([#339](https://github.com/Lullabot/sandbar/issues/339)) ([5da906b](https://github.com/Lullabot/sandbar/commit/5da906b0046f1c565f077a0aad81a85df2caf9ec))
* **lima:** recover from the Lima 2.3.0 limactl start event-log race ([#338](https://github.com/Lullabot/sandbar/issues/338)) ([415ea5b](https://github.com/Lullabot/sandbar/commit/415ea5b2d443b26b5092c20e8bdf58b38e33f01e))
* **profiles:** serialize profiles.yaml writes behind the state lock ([#323](https://github.com/Lullabot/sandbar/issues/323)) ([4af83ac](https://github.com/Lullabot/sandbar/commit/4af83acb5e559ef5f92620bbc49ff2151d6afc13))
* **reset:** install launchers outside so resets updates them ([#333](https://github.com/Lullabot/sandbar/issues/333)) ([e0458a2](https://github.com/Lullabot/sandbar/commit/e0458a2e9dd8c6e2ed5361d88e5c49303135f849))
* **reset:** install the tmux config as /etc/tmux.conf so resets update it ([#336](https://github.com/Lullabot/sandbar/issues/336)) ([014d233](https://github.com/Lullabot/sandbar/commit/014d23375421a6688b42d1b4292ecc5998e529d2))
* **reset:** refresh self-review skills in restored checkouts ([#334](https://github.com/Lullabot/sandbar/issues/334)) ([5da7e33](https://github.com/Lullabot/sandbar/commit/5da7e33aa79f7bebc506982425885ccf4ed5e340))

## [0.17.0](https://github.com/Lullabot/sandbar/compare/v0.16.0...v0.17.0) (2026-11-03)


### Features

* **agents:** add global context information ([#255](https://github.com/Lullabot/sandbar/issues/255)) ([e054257](https://github.com/Lullabot/sandbar/commit/e054257012a625fdd196c57f491b1be4c82b10bf))
* **agents:** keep edited agent settings when a reset updates their defaults ([#316](https://github.com/Lullabot/sandbar/issues/316)) ([bd2ed40](https://github.com/Lullabot/sandbar/commit/bd2ed407be47c8cf25845187c39db3f93a535bfc))
* **baseimage:** update base-image-2026.11.03.011648 ([#320](https://github.com/Lullabot/sandbar/issues/320)) ([fae4bb5](https://github.com/Lullabot/sandbar/commit/fae4bb5873213ceabc59ecd4ae044b103eb8a0f3))
* **claude:** default to auto mode, with a one-time bypass opt-in ([#321](https://github.com/Lullabot/sandbar/issues/321)) ([a65b56c](https://github.com/Lullabot/sandbar/commit/a65b56c7e46bbb6fc56557afd55b9663dbb18f88))
* **deps:** update dependency @self-review/serve to v2 ([#257](https://github.com/Lullabot/sandbar/issues/257)) ([137fe2b](https://github.com/Lullabot/sandbar/commit/137fe2b092409dc300cdb4015bcfc54cf8611895))
* **provider:** record the base and setup revisions each VM was built from ([#312](https://github.com/Lullabot/sandbar/issues/312)) ([b786cbd](https://github.com/Lullabot/sandbar/commit/b786cbd5cf0e7b79036436110b8f12a7597e10a7))
* rename sand to sandbar with a warning compatibility symlink ([#261](https://github.com/Lullabot/sandbar/issues/261)) ([be21a8c](https://github.com/Lullabot/sandbar/commit/be21a8c2039c6949fb367481b6be0c197d467de6))
* **reset:** keep edited home files when a preserved-home reset updates defaults ([#315](https://github.com/Lullabot/sandbar/issues/315)) ([3c12eb5](https://github.com/Lullabot/sandbar/commit/3c12eb5390eb916d8e5c85f64d328d67026aa4b2))
* show VM base and setup update notices ([#314](https://github.com/Lullabot/sandbar/issues/314)) ([8dd9e6b](https://github.com/Lullabot/sandbar/commit/8dd9e6b95a88e70cecc130ca0a919623dce99153))
* **template:** judge template freshness by the source VM's recorded revision ([#313](https://github.com/Lullabot/sandbar/issues/313)) ([ce20b76](https://github.com/Lullabot/sandbar/commit/ce20b76fe981c365a8d825875369c43474e5c5ce))


### Bug Fixes

* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to 835ad00 ([#294](https://github.com/Lullabot/sandbar/issues/294)) ([5474b56](https://github.com/Lullabot/sandbar/commit/5474b569f370ac1bfd6765f86bb5fe54a26a9de0))
* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to ac49f62 ([#299](https://github.com/Lullabot/sandbar/issues/299)) ([36a0cc5](https://github.com/Lullabot/sandbar/commit/36a0cc5996bd6a838687a0eacd5ecfc8bffe516d))
* **deps:** update module charm.land/bubbletea/v2 to v2.1.1 ([#298](https://github.com/Lullabot/sandbar/issues/298)) ([3856498](https://github.com/Lullabot/sandbar/commit/3856498202aaf1690706a28a8e46f43463c7bd4e))
* **project:** leave a preserved home's stored GitLab credentials alone ([#317](https://github.com/Lullabot/sandbar/issues/317)) ([991d2bf](https://github.com/Lullabot/sandbar/commit/991d2bfa7c83e0f3341c2ae0ba0a957cef3825e3))


### Performance Improvements

* **provision:** install the selected coding agents concurrently ([#303](https://github.com/Lullabot/sandbar/issues/303)) ([4032c76](https://github.com/Lullabot/sandbar/commit/4032c7683e592e0cbfd6845a2002dc1966b0515d))

## [0.16.0](https://github.com/Lullabot/sandbar/compare/v0.15.0...v0.16.0) (2026-10-27)


### Features

* mark every VM as a Lullabot agent environment ([#292](https://github.com/Lullabot/sandbar/issues/292)) ([1e73662](https://github.com/Lullabot/sandbar/commit/1e7366236c4bbdb802d88acffead3ce3270d214f))

## [0.15.0](https://github.com/Lullabot/sandbar/compare/v0.14.0...v0.15.0) (2026-10-23)


### Features

* enable Proxmox VM startup at host boot by default ([#260](https://github.com/Lullabot/sandbar/issues/260)) ([87edb0d](https://github.com/Lullabot/sandbar/commit/87edb0d81f07c24373a46ef7ace95b41a5bbb4db))


### Bug Fixes

* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to 43427fd ([#276](https://github.com/Lullabot/sandbar/issues/276)) ([1a3389d](https://github.com/Lullabot/sandbar/commit/1a3389dcdf5fafc3ffebaa0050a61e4c2bfabfb8))
* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to ad85c59 ([#258](https://github.com/Lullabot/sandbar/issues/258)) ([034efa7](https://github.com/Lullabot/sandbar/commit/034efa786efdfb5eff9a7793a9b17b66130e4364))
* **deps:** update github.com/charmbracelet/x/exp/teatest/v2 digest to cb897cb ([#282](https://github.com/Lullabot/sandbar/issues/282)) ([00b1a83](https://github.com/Lullabot/sandbar/commit/00b1a83aaf47891cb54c43bea97895f61a0a54af))
* **deps:** update module charm.land/bubbletea/v2 to v2.1.0 ([#272](https://github.com/Lullabot/sandbar/issues/272)) ([6e6a39e](https://github.com/Lullabot/sandbar/commit/6e6a39ec806117c5fa59e6ac3814bd98822de729))
* **deps:** update module golang.org/x/sys to v0.49.0 ([#267](https://github.com/Lullabot/sandbar/issues/267)) ([4ac4683](https://github.com/Lullabot/sandbar/commit/4ac4683c58879fa318db8706d4bc1608815860e9))
* **proxmox:** decode VM CPU allocation from maxcpu ([#264](https://github.com/Lullabot/sandbar/issues/264)) ([0e3f24a](https://github.com/Lullabot/sandbar/commit/0e3f24a2881cad3b553652e028189fa827cb57c9))
* **ui:** confirm board restart and shutdown actions ([#265](https://github.com/Lullabot/sandbar/issues/265)) ([58bf77e](https://github.com/Lullabot/sandbar/commit/58bf77e97005987a221f184f882880285f926b39))
* **ui:** retain SSH monitoring connections while idle ([#263](https://github.com/Lullabot/sandbar/issues/263)) ([d97b36d](https://github.com/Lullabot/sandbar/commit/d97b36dcc1032a25d6140a0be568cd90df38ad6d))

## [0.14.0](https://github.com/Lullabot/sandbar/compare/v0.13.0...v0.14.0) (2026-10-01)


### Features

* **claude:** provision native notifications for the host terminal ([#250](https://github.com/Lullabot/sandbar/issues/250)) ([b51f1d8](https://github.com/Lullabot/sandbar/commit/b51f1d8936927689d0f157d98c978b9ecdd57023)), closes [#31](https://github.com/Lullabot/sandbar/issues/31)
* **reset:** add `sand reset NAME --from-backup DIR` to finish a failed reset ([424346a](https://github.com/Lullabot/sandbar/commit/424346a5cd54d1cb12908723ab2fe5c280c7364e))
* support drag-and-drop paths for upload and download ([#244](https://github.com/Lullabot/sandbar/issues/244)) ([34daccf](https://github.com/Lullabot/sandbar/commit/34daccf57f5849d1e84f1e2a3b098c650103eb95)), closes [#163](https://github.com/Lullabot/sandbar/issues/163)
* support GitLab onboarding ([#248](https://github.com/Lullabot/sandbar/issues/248)) ([b6c4e2a](https://github.com/Lullabot/sandbar/commit/b6c4e2ac99399c12389c5e1bc933bb5e2423e719)), closes [#188](https://github.com/Lullabot/sandbar/issues/188)


### Bug Fixes

* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260927004216-9c77d672503d ([#245](https://github.com/Lullabot/sandbar/issues/245)) ([32fc7d7](https://github.com/Lullabot/sandbar/commit/32fc7d7be668d846a6396439a9f7ba7f44aa8083))
* **reset:** ready the base image before deleting the VM ([6d2807a](https://github.com/Lullabot/sandbar/commit/6d2807a2d37a6578ff01fa3116117671b0ee7ff9))
* **reset:** reuse saved GitHub and GitLab clone tokens ([#252](https://github.com/Lullabot/sandbar/issues/252)) ([5140d16](https://github.com/Lullabot/sandbar/commit/5140d16d77dc922a48c31b600736b4e296ffcae4)), closes [#204](https://github.com/Lullabot/sandbar/issues/204)
* **tmux:** support Claude Code terminal features and nested sessions ([#249](https://github.com/Lullabot/sandbar/issues/249)) ([fefceb2](https://github.com/Lullabot/sandbar/commit/fefceb21b8d42ea8601d25caecc4e7a18f242409)), closes [#31](https://github.com/Lullabot/sandbar/issues/31)

## [0.13.0](https://github.com/Lullabot/sandbar/compare/v0.12.0...v0.13.0) (2026-09-29)


### Features

* add verified base image acquisition ([a5c0b61](https://github.com/Lullabot/sandbar/commit/a5c0b61a86eef90bfca0cffde546089608c810cc))
* **claude:** make remote control opt-in ([#234](https://github.com/Lullabot/sandbar/issues/234)) ([4434d0e](https://github.com/Lullabot/sandbar/commit/4434d0e8e51b47a35246481cae363a544ae5f27b)), closes [#87](https://github.com/Lullabot/sandbar/issues/87) [#229](https://github.com/Lullabot/sandbar/issues/229)
* **cli:** add golden template commands ([6d4221d](https://github.com/Lullabot/sandbar/commit/6d4221d2a781c595385399c105079fdb014c19a3))
* **docs:** document golden VM templates ([427b9e4](https://github.com/Lullabot/sandbar/commit/427b9e44a9a6c163745feaf4400ce79f270e4ced))
* **image-build:** add reusable base image builder ([0840699](https://github.com/Lullabot/sandbar/commit/0840699bc4a3bcb83805076da9cdce87e261fc7e))
* **image-build:** add sand_image_build flag and record the baseline ([edbe8c8](https://github.com/Lullabot/sandbar/commit/edbe8c8b95b73aaf313529a33ba38d147df2ba57))
* **image-build:** build the all-tools base image in a chroot ([0ff12a9](https://github.com/Lullabot/sandbar/commit/0ff12a9566866c60302cada3210090d3ad24845b))
* **image-build:** optimize baked image footprint ([8aac40d](https://github.com/Lullabot/sandbar/commit/8aac40da002df1a6c42d319027cf3381689abf43))
* **image-build:** prepare baked image foundation ([bc5b87d](https://github.com/Lullabot/sandbar/commit/bc5b87dc0230dcf104e4acc32c7c8a2dde0dad19))
* **lima:** boot shared base from verified image ([#239](https://github.com/Lullabot/sandbar/issues/239)) ([2765c53](https://github.com/Lullabot/sandbar/commit/2765c534a422882221a5b96bde91bb0736311702))
* **provider:** snapshot and clone golden templates ([f7f55ac](https://github.com/Lullabot/sandbar/commit/f7f55ac2f5facd8f00d60f609a50dc28d08d0a3b))
* **proxmox:** build templates from baked image without base playbook ([fcca706](https://github.com/Lullabot/sandbar/commit/fcca70646fbe045ee25ec70401f23350fcbce324))
* **registry:** model golden VM templates ([e78bb92](https://github.com/Lullabot/sandbar/commit/e78bb9297ccdaf215c47867b12b432160949021c))
* **releases:** add daily update checker ([282850c](https://github.com/Lullabot/sandbar/commit/282850cd91ec72395ba5bd5615879fc5f3795fd2))
* show Proxmox template clone progress ([c8f61c4](https://github.com/Lullabot/sandbar/commit/c8f61c43ab0a4fa6bf524f47277bb7115bc0765f))
* stop asking about DDEV, Go and Java at create ([b69b132](https://github.com/Lullabot/sandbar/commit/b69b132752b257f9b9e0ae37d73bfd7a5e3b7342))
* support self-review commit ranges and bases ([#243](https://github.com/Lullabot/sandbar/issues/243)) ([876164d](https://github.com/Lullabot/sandbar/commit/876164d9a454e5c28ada323f7be27244a7560799)), closes [#226](https://github.com/Lullabot/sandbar/issues/226)
* **ui:** add first-run onboarding and update notice ([e13f037](https://github.com/Lullabot/sandbar/commit/e13f03704b1470e2ebd5eabece6323b0bdac9f48)), closes [#88](https://github.com/Lullabot/sandbar/issues/88) [#150](https://github.com/Lullabot/sandbar/issues/150) [#228](https://github.com/Lullabot/sandbar/issues/228)
* **ui:** add golden template workflows ([d9fd811](https://github.com/Lullabot/sandbar/commit/d9fd811c523468682f3c24bc2a689ea2fbc45b19))
* wip ([010fe37](https://github.com/Lullabot/sandbar/commit/010fe37eb746fef7951874fa124123537d26988e))


### Bug Fixes

* **deps:** update module charm.land/bubbletea/v2 to v2.0.10 ([#231](https://github.com/Lullabot/sandbar/issues/231)) ([a015814](https://github.com/Lullabot/sandbar/commit/a0158148a5d869878a611e81161faf5c94d502a6))
* **deps:** update module github.com/charmbracelet/x/exp/golden to v0.1.0 ([#232](https://github.com/Lullabot/sandbar/issues/232)) ([6665482](https://github.com/Lullabot/sandbar/commit/6665482a6a4eba0dae064fbb6103e7104b17d0b4))
* leave baked image login to cloud-init ([3319d81](https://github.com/Lullabot/sandbar/commit/3319d81c4b5134f319a42d32d46eb3a641f36089))
* pin corrected baked image release ([2eb1ac2](https://github.com/Lullabot/sandbar/commit/2eb1ac2a496d3c80a2e9dc3c73fab04b44cc5650))
* **provision:** renew DHCP hostname after clone ([7160516](https://github.com/Lullabot/sandbar/commit/7160516ab39b1640fa48a896a26b2aa8241758fc))
* **review:** expose self-review skills to Claude Code ([#233](https://github.com/Lullabot/sandbar/issues/233)) ([a91625f](https://github.com/Lullabot/sandbar/commit/a91625fbdf28d3b5d046e4dba5edd9fedf7948f7)), closes [#224](https://github.com/Lullabot/sandbar/issues/224)
* **ui:** clarify onboarding report action ([899fe19](https://github.com/Lullabot/sandbar/commit/899fe194a2bfa9cb8d2fb58bf053ce08e16c8f6a)), closes [#228](https://github.com/Lullabot/sandbar/issues/228)
* **ui:** warn on application memory pressure ([#227](https://github.com/Lullabot/sandbar/issues/227)) ([bf705b8](https://github.com/Lullabot/sandbar/commit/bf705b8d43f177638b3067218a49f7f03823805b))
* version Proxmox image cache keys ([94cf384](https://github.com/Lullabot/sandbar/commit/94cf3847ead994c4437b1fe6b0066d863a11c0af))

## [0.12.0](https://github.com/Lullabot/sandbar/compare/v0.11.1...v0.12.0) (2026-09-24)


### Features

* **codex:** add remote control onboarding ([#216](https://github.com/Lullabot/sandbar/issues/216)) ([7caf5b4](https://github.com/Lullabot/sandbar/commit/7caf5b42c0b1d869d973a90f4e4886dc70182073))
* genericize coding agent support ([#209](https://github.com/Lullabot/sandbar/issues/209)) ([11501e5](https://github.com/Lullabot/sandbar/commit/11501e5629c9838ab5f0328f81601f12e9b5837b))
* **lima:** report host-side VM memory use ([153d808](https://github.com/Lullabot/sandbar/commit/153d808cf5581a1c9c9ba4da67a0a504f6610246))
* **provider:** expose Proxmox memory reclaim capability ([fbd1374](https://github.com/Lullabot/sandbar/commit/fbd1374984087eadb4b45b94fdce80b17af397ef))
* **review:** install self-review skills during provisioning ([#211](https://github.com/Lullabot/sandbar/issues/211)) ([cf76e63](https://github.com/Lullabot/sandbar/commit/cf76e6348c74b92918d2c5bdd4f81d1392e33487))
* support image paste across coding agents ([#212](https://github.com/Lullabot/sandbar/issues/212)) ([a8f040b](https://github.com/Lullabot/sandbar/commit/a8f040b0411dd305b1fbb5ca1d44bd1cbbd62a8d))
* **ui:** show host memory and reclaim Proxmox cache ([7fd9e58](https://github.com/Lullabot/sandbar/commit/7fd9e586a2c8f1ed04288d9b9e8c3b651fb40df1))


### Bug Fixes

* **create:** show safe project clone failures ([68ae189](https://github.com/Lullabot/sandbar/commit/68ae18936d0c556bf9d91be915cca75e0e5d38af))
* **deps:** update github.com/charmbracelet/x/exp/golden digest to 53e2afe ([#218](https://github.com/Lullabot/sandbar/issues/218)) ([a68b75f](https://github.com/Lullabot/sandbar/commit/a68b75f3cb73aa2565d327430172cb5f618bae7a))
* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260920004010-53e2afe73ae5 ([#219](https://github.com/Lullabot/sandbar/issues/219)) ([0cead77](https://github.com/Lullabot/sandbar/commit/0cead771c5ad188a1bd2a851e950f3876959240a))
* **provision:** generalize machine identity before cloning ([#221](https://github.com/Lullabot/sandbar/issues/221)) ([651703e](https://github.com/Lullabot/sandbar/commit/651703eba02d9b060875f923097ffeb90e27a033))

## [0.11.1](https://github.com/Lullabot/sandbar/compare/v0.11.0...v0.11.1) (2026-09-21)


### Bug Fixes

* **reset:** exclude cache directories from preserved state ([9460408](https://github.com/Lullabot/sandbar/commit/946040815e1baef961c7e5f1a02a0d65d540856f))

## [0.11.0](https://github.com/Lullabot/sandbar/compare/v0.10.1...v0.11.0) (2026-09-21)


### Features

* **cli:** sand reset, and CLI/TUI parity for the host secrets store ([614d3b0](https://github.com/Lullabot/sandbar/commit/614d3b08c9b7f2c546147d7c797b19aaf79b5ba6))
* **create:** check a VM name against the backend before building ([d1c0487](https://github.com/Lullabot/sandbar/commit/d1c0487dc28158648a911bf83fc414634e57783e))
* **land:** review a VM checkout in a browser, from the CLI ([d192b73](https://github.com/Lullabot/sandbar/commit/d192b733a570deaca52597800c3669a1ff440778))
* **provider:** add a ForwardArgv seam for reaching a guest loopback port ([a5be60d](https://github.com/Lullabot/sandbar/commit/a5be60dde33c15b2cc7f30e30a51f61fc3ab51f8))
* **provision:** install the browser review tool in the base image ([9fc3b95](https://github.com/Lullabot/sandbar/commit/9fc3b95ab04238695661ffe1ca651466d8113f49))
* **proxmox:** keep a VM's MAC address across a rebuild ([#193](https://github.com/Lullabot/sandbar/issues/193)) ([9e922c7](https://github.com/Lullabot/sandbar/commit/9e922c7a7d0d57059e01d810fef4d40ced502ef7))
* **reset:** preserve any checkout, or the whole home directory ([c459e25](https://github.com/Lullabot/sandbar/commit/c459e25a12e999f56d41432cdbbaeefa96cc6500))
* **reset:** report progress while preserved data is copied ([2e909f8](https://github.com/Lullabot/sandbar/commit/2e909f8216bbbe34db2d7abb82390ae8e3ce0106))
* **ui:** lock the preserve rows a whole-home reset already covers ([f90bd43](https://github.com/Lullabot/sandbar/commit/f90bd43de66e0fa0b11dad20854fd2727ce0ca3f))
* **ui:** review a VM checkout from the Landing pane ([773cc2f](https://github.com/Lullabot/sandbar/commit/773cc2f9440c82ffd84ce6d083db6e59526c874e))


### Bug Fixes

* **drupalorg:** collect against the canonical base branch, refuse merges ([8688b7c](https://github.com/Lullabot/sandbar/commit/8688b7cda7cea256efb9cd20b222638eae504fb1))
* **drupalorg:** refuse a diverged fork, create branches from the parent ([3021327](https://github.com/Lullabot/sandbar/commit/3021327ef870aa2a4a6966355227118362658a49))
* **land:** count only commits that exist nowhere but the VM ([06a8e2f](https://github.com/Lullabot/sandbar/commit/06a8e2fa1e957ef0070c492b778e2f09d9c702dc))
* **lima,provision:** a clone provisions from THIS run's playbook, not the base's ([#173](https://github.com/Lullabot/sandbar/issues/173)) ([16906a0](https://github.com/Lullabot/sandbar/commit/16906a00049577bd1f946d4e7023e98ba8bebe15))
* **provision:** a reset preserves what the GUEST actually holds ([#174](https://github.com/Lullabot/sandbar/issues/174)) ([ff3dbf5](https://github.com/Lullabot/sandbar/commit/ff3dbf5bbafd393cedcba13514428acceedd5369))
* **provision:** drop a reset's staging dir while the source VM is still intact ([#175](https://github.com/Lullabot/sandbar/issues/175)) ([e4cf60a](https://github.com/Lullabot/sandbar/commit/e4cf60ac9098d2dfc80cfc87c0070a55091e33ea))
* **proxmox,ansible:** keep a rebuilt VM's lease, and stop clones claiming the base's name ([60f73cd](https://github.com/Lullabot/sandbar/commit/60f73cdca0fa6b0b2366e3e0b0e1cb5fb702e001))
* **registry,secrets:** serialize the host state files behind an advisory lock ([#172](https://github.com/Lullabot/sandbar/issues/172)) ([9527238](https://github.com/Lullabot/sandbar/commit/95272387b3f9596b75b08a312261279120471f1d))
* **reset:** the preserve row counts work that exists nowhere else ([dbe0b62](https://github.com/Lullabot/sandbar/commit/dbe0b623fbe16adffd2c0885037fc017e4d0ba50))
* **sand:** `--recreate` rebuilds the VM it was pointed at, not a default one ([#176](https://github.com/Lullabot/sandbar/issues/176)) ([b5d75c9](https://github.com/Lullabot/sandbar/commit/b5d75c9a67e16275f4187ea5e1ea25249be619e8))
* **ui,drupalorg:** wrap publish errors, shorten the merge refusal ([0838f96](https://github.com/Lullabot/sandbar/commit/0838f96503de7cf17ca0b1b4710a70d41f282307))
* **ui:** a reset cannot change the VM's repo ([#177](https://github.com/Lullabot/sandbar/issues/177)) ([9dd75a1](https://github.com/Lullabot/sandbar/commit/9dd75a13e01ba5a2d7ab683378d69c872dab7b4a))


### Performance Improvements

* **reset:** compress preserved data with zstd instead of gzip ([21cd054](https://github.com/Lullabot/sandbar/commit/21cd05407f7b433fa151c89c005af4974dfb303e))
* **reset:** cut the guest IO a preserved copy has to pay ([992b145](https://github.com/Lullabot/sandbar/commit/992b1458d71836d005b24ba7c8ae2fb30468cdbd))


### Reverts

* **lima,profiles:** drop the Windows support added in [#168](https://github.com/Lullabot/sandbar/issues/168) and [#170](https://github.com/Lullabot/sandbar/issues/170) ([#181](https://github.com/Lullabot/sandbar/issues/181)) ([43f4484](https://github.com/Lullabot/sandbar/commit/43f44842de2ebcaf00c61ba6396ddc29c3793736))

## [0.10.1](https://github.com/Lullabot/sandbar/compare/v0.10.0...v0.10.1) (2026-09-17)


### Bug Fixes

* **deps:** update github.com/charmbracelet/x/exp/golden digest to c615ff2 ([#182](https://github.com/Lullabot/sandbar/issues/182)) ([f48c402](https://github.com/Lullabot/sandbar/commit/f48c402d193579d41e1c21b13d59ca03f7693f2b))
* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260913004009-c615ff2f7805 ([#183](https://github.com/Lullabot/sandbar/issues/183)) ([d7a9c2a](https://github.com/Lullabot/sandbar/commit/d7a9c2ae6ce377a446b95b3ed9cc209933f5d08a))
* **drupalorg,ui:** post-publish reset doens't trigger if the checkout is dirty ([#185](https://github.com/Lullabot/sandbar/issues/185)) ([f4fff8e](https://github.com/Lullabot/sandbar/commit/f4fff8e2d53cba3d449850bbca44c885a0d39640))

## [0.10.0](https://github.com/Lullabot/sandbar/compare/v0.9.1...v0.10.0) (2026-09-14)


### Features

* **drupalorg:** destination guard, confirmation, and guest collection ([4da44de](https://github.com/Lullabot/sandbar/commit/4da44dea34c20ab6c97eb3bd39b97d0677173061))
* **drupalorg:** payload type, host PAT loader, and anonymous GitLab client ([a82c372](https://github.com/Lullabot/sandbar/commit/a82c372ea3be38e2c10a292b40dd805507c50ffe))
* **drupalorg:** reconcile the checkout after a publish ([94b11fb](https://github.com/Lullabot/sandbar/commit/94b11fb8a9adf29d61e613fdfe55f359383fb475))
* **drupalorg:** replay commits to an issue fork and open its merge request ([ceee697](https://github.com/Lullabot/sandbar/commit/ceee6976b7984383a2632c9d86046976d9b59513))
* **drupalorg:** title merge requests after their issue ([d0938c5](https://github.com/Lullabot/sandbar/commit/d0938c5c79f0e8c896f2646ea9a43e55f39d42fc))
* **lima:** give the host lock a Windows implementation ([#168](https://github.com/Lullabot/sandbar/issues/168)) ([158798c](https://github.com/Lullabot/sandbar/commit/158798c40bd144c40385d884d1b779bbf1f960a4))
* **sand,ui:** publish to drupal.org from the CLI and the Landing pane ([1177e09](https://github.com/Lullabot/sandbar/commit/1177e091797a79443d45884420e57a6f23a69154))
* **sand,ui:** tmux control-mode attach via `sand shell --cc` ([#158](https://github.com/Lullabot/sandbar/issues/158)) ([16ccca8](https://github.com/Lullabot/sandbar/commit/16ccca8a2378e637fcf58c6304dc2aa191519627))


### Bug Fixes

* **checkouts:** find linked worktrees via git, not the find depth cap ([#166](https://github.com/Lullabot/sandbar/issues/166)) ([e4c3e58](https://github.com/Lullabot/sandbar/commit/e4c3e5890a901101527586fd39ffa5f498e6565d))
* **deps:** update github.com/charmbracelet/x/exp/golden digest to 6f6ad8b ([#156](https://github.com/Lullabot/sandbar/issues/156)) ([b46267c](https://github.com/Lullabot/sandbar/commit/b46267cc14abeee109ec6785872bd7fc38703de0))
* **deps:** update github.com/charmbracelet/x/exp/golden digest to 96af6d2 ([#143](https://github.com/Lullabot/sandbar/issues/143)) ([0c3241a](https://github.com/Lullabot/sandbar/commit/0c3241ad2a0d59c261fbfb2b3a4965e30fd9941b))
* **deps:** update module charm.land/bubbles/v2 to v2.2.1 ([#146](https://github.com/Lullabot/sandbar/issues/146)) ([8c2fa6c](https://github.com/Lullabot/sandbar/commit/8c2fa6c38affa910637af7a8c3413931164672d9))
* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260823001701-96af6d2cb5f6 ([#144](https://github.com/Lullabot/sandbar/issues/144)) ([e33c17f](https://github.com/Lullabot/sandbar/commit/e33c17f9901250a1b3b70d661799e4f0c29a4c14))
* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260902165432-6f6ad8b37b0a ([#157](https://github.com/Lullabot/sandbar/issues/157)) ([474698d](https://github.com/Lullabot/sandbar/commit/474698d4e524ca6190ea8022e777370749d2d5cc))
* **deps:** update module golang.org/x/sys to v0.48.0 ([#161](https://github.com/Lullabot/sandbar/issues/161)) ([8a4f2be](https://github.com/Lullabot/sandbar/commit/8a4f2befe0e6a9e99596555a751d2daba9c69efa))
* **drupalorg,ui:** recognize git.drupal.org, drupal.org's SSH git host ([#165](https://github.com/Lullabot/sandbar/issues/165)) ([6efe9f8](https://github.com/Lullabot/sandbar/commit/6efe9f83313e9040db59d49ae55c147c67b8a841))
* **drupalorg:** read the issue from the checkout's own fork remote ([038b75b](https://github.com/Lullabot/sandbar/commit/038b75bc464dcd19abf289dfdd6cebdc83d6b3c0))
* **profiles:** check token file exposure by DACL on Windows ([#170](https://github.com/Lullabot/sandbar/issues/170)) ([1669b57](https://github.com/Lullabot/sandbar/commit/1669b57f3438fe0cf369abe542e599257f40f383))
* **provision:** stage the apt cache seed on disk, not in /tmp ([#160](https://github.com/Lullabot/sandbar/issues/160)) ([e881fc2](https://github.com/Lullabot/sandbar/commit/e881fc29fcff7fe41733787404f116ccc8b3df6f))

## [0.9.1](https://github.com/Lullabot/sandbar/compare/v0.9.0...v0.9.1) (2026-08-25)


### Bug Fixes

* **deps:** update github.com/charmbracelet/x/exp/golden digest to 3755eba ([#125](https://github.com/Lullabot/sandbar/issues/125)) ([32bd07e](https://github.com/Lullabot/sandbar/commit/32bd07eb8a101faec7740d9d87a49920d29f4b93))
* **deps:** update github.com/charmbracelet/x/exp/golden digest to 68d539d ([#135](https://github.com/Lullabot/sandbar/issues/135)) ([56ebfe3](https://github.com/Lullabot/sandbar/commit/56ebfe3eb8c3b645425e295f7c80062ef298ff5a))
* **deps:** update github.com/charmbracelet/x/exp/golden digest to 7e2d3e6 ([#120](https://github.com/Lullabot/sandbar/issues/120)) ([b374344](https://github.com/Lullabot/sandbar/commit/b3743442c09b48201820ccd3595b5a7f804dc61f))
* **deps:** update module charm.land/bubbles/v2 to v2.2.0 ([#140](https://github.com/Lullabot/sandbar/issues/140)) ([14726b1](https://github.com/Lullabot/sandbar/commit/14726b1d63354eeba8eb26081a38c96b90e095e3))
* **deps:** update module charm.land/bubbletea/v2 to v2.0.9 ([#139](https://github.com/Lullabot/sandbar/issues/139)) ([39a7fef](https://github.com/Lullabot/sandbar/commit/39a7fef762b694961bedfff48159e526404cae04))
* **deps:** update module charm.land/lipgloss/v2 to v2.0.6 ([#129](https://github.com/Lullabot/sandbar/issues/129)) ([26b003f](https://github.com/Lullabot/sandbar/commit/26b003f896bc451ad0e2190b03ea9454f84b4247))
* **deps:** update module github.com/charmbracelet/x/ansi to v0.11.8 ([#130](https://github.com/Lullabot/sandbar/issues/130)) ([ef7687f](https://github.com/Lullabot/sandbar/commit/ef7687fe321f773c9db9949031077f7a45b906a4))
* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260730164118-7e2d3e6c5238 ([#121](https://github.com/Lullabot/sandbar/issues/121)) ([feb9bb8](https://github.com/Lullabot/sandbar/commit/feb9bb8c2cf39d5f3920c456c9f8921d9a75cf83))
* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260803091719-3755ebad01b1 ([#126](https://github.com/Lullabot/sandbar/issues/126)) ([903bbf3](https://github.com/Lullabot/sandbar/commit/903bbf31aef1969977b4e82e9f2d883d213ebed6))
* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260816001655-68d539dca504 ([#136](https://github.com/Lullabot/sandbar/issues/136)) ([7926f8b](https://github.com/Lullabot/sandbar/commit/7926f8bf78875f2e250b66564f038285641bc6c3))
* interrupted provisions that still succeed leave stale data for the UI ([#141](https://github.com/Lullabot/sandbar/issues/141)) ([2c4053b](https://github.com/Lullabot/sandbar/commit/2c4053b2b9bc5b8134d3d6ada94e3285b8c62ef5))
* **provision:** keep a failed create's logs before deleting the instance dir ([#127](https://github.com/Lullabot/sandbar/issues/127)) ([04b5197](https://github.com/Lullabot/sandbar/commit/04b519724cb491e1b2815d78cecea4fbb7231015))
* quit ssh burst ([#142](https://github.com/Lullabot/sandbar/issues/142)) ([4e8cfb9](https://github.com/Lullabot/sandbar/commit/4e8cfb9d9d369e937d589ca528cfbcf3bc69bafa))

## [0.9.0](https://github.com/Lullabot/sandbar/compare/v0.8.0...v0.9.0) (2026-07-31)


### Features

* **provider:** implement Provider.RunArgv for the Proxmox backend ([71cafc5](https://github.com/Lullabot/sandbar/commit/71cafc535996adfc923da834c1bfa550774e78d0))
* **provider:** Proxmox golden-template methods and opt-in e2e suite ([a9025b7](https://github.com/Lullabot/sandbar/commit/a9025b762795d39bbf4d54b5677934643debed23))
* **provider:** Proxmox host and per-VM stats from the API ([5e78b64](https://github.com/Lullabot/sandbar/commit/5e78b641eafdfe9fe3f654da02e873658af3204d))
* **provider:** Proxmox provider core — discovery, power, guest transport ([16d83e9](https://github.com/Lullabot/sandbar/commit/16d83e9e07baab05fc1e2fa9a460e8311fb79836))
* **provider:** Proxmox provisioning, provenance, and profile wiring ([34e5ede](https://github.com/Lullabot/sandbar/commit/34e5edef2cfdc6535807a9a04534f9479d104393))
* **provider:** require Proxmox VE 9.0, drop 8.x support ([77f123e](https://github.com/Lullabot/sandbar/commit/77f123e0b096031ed638496c39c6161b49d55b82))
* **provision:** set the guest timezone from the host instead of UTC ([#109](https://github.com/Lullabot/sandbar/issues/109)) ([f09a15d](https://github.com/Lullabot/sandbar/commit/f09a15dd036d85243cdf63d3979381fb59720445))
* **proxmox,ui:** show a Proxmox VM's architecture, and never a blank badge ([10f68a3](https://github.com/Lullabot/sandbar/commit/10f68a3b6d9fba5ef65576949fb3ba5ddbfd7f4b))
* **proxmox:** configurable base_image (golden-image support) ([bece4a9](https://github.com/Lullabot/sandbar/commit/bece4a931f40cddef954830b538cef29e9aa18e4))
* **proxmox:** decouple the cloud-image storage from the VM-disk storage ([a965aeb](https://github.com/Lullabot/sandbar/commit/a965aeb18882cd51eb10b10a2bbb6895c5a83b16))
* **proxmox:** default base_image to the project golden image ([c264963](https://github.com/Lullabot/sandbar/commit/c264963bcc21fb4f9c473b644796b32212136830))
* **proxmox:** name the layer that failed, and keep a failed VM on request ([0fab6aa](https://github.com/Lullabot/sandbar/commit/0fab6aaf2dd1493bf870b69d4218da271d769c1a))
* **pve,profiles:** Proxmox API client foundations and proxmox profile type ([bd364f9](https://github.com/Lullabot/sandbar/commit/bd364f9bb2947d6471a5b8a6279e8d3384330ad4))
* **pve:** VM lifecycle, guest-agent, and node/storage stats endpoints ([ce0f526](https://github.com/Lullabot/sandbar/commit/ce0f52661c15b81c0912785eca0f8baa23b31b34))
* **ui:** per-field help on the connection profile forms ([7bd148e](https://github.com/Lullabot/sandbar/commit/7bd148e3c4362db1df4dcf37ed2b9433cb7d7943))
* **ui:** Proxmox connection-profile form with an insecure checkbox ([2fadd1b](https://github.com/Lullabot/sandbar/commit/2fadd1be6e1a96f1a4522090697e79d506bbb9fd))
* **ui:** scroll bar on the tile grid, so a small window stops lying ([9782afa](https://github.com/Lullabot/sandbar/commit/9782afa0a44807e46d67c7adf4508d510c75bd6b))
* **ui:** show every Proxmox field in the profile form ([7a21fe0](https://github.com/Lullabot/sandbar/commit/7a21fe0172bc9437c81855a3e8a43ebeaf79e3bc))
* **ui:** show the current Ansible task's elapsed time on a building tile ([b97703d](https://github.com/Lullabot/sandbar/commit/b97703dc8e398e9a6b4337c617fc7aac4bb6f392))
* **ui:** type picker when creating a connection profile ([848d770](https://github.com/Lullabot/sandbar/commit/848d7700cc18c29a5d7784d44642adab09a065d9))


### Bug Fixes

* address code-review findings across the proxmox/TUI branch ([78e9ed9](https://github.com/Lullabot/sandbar/commit/78e9ed98946605b479dc92a266b63edd23670d69))
* **ansible:** retry base-package apt install on transient mirror resets ([baf5bc2](https://github.com/Lullabot/sandbar/commit/baf5bc2c47cf77a7f7dd3b1db75f0bc04fe32ad7))
* **deps:** update github.com/charmbracelet/x/exp/golden digest to 3eef36e ([#102](https://github.com/Lullabot/sandbar/issues/102)) ([ae82a38](https://github.com/Lullabot/sandbar/commit/ae82a38a9d0a92424d3354a25b484c3ce490b58f))
* **deps:** update github.com/charmbracelet/x/exp/golden digest to 41c9e6b ([#114](https://github.com/Lullabot/sandbar/issues/114)) ([56751e6](https://github.com/Lullabot/sandbar/commit/56751e6a5625e0b850013a81541ed251b877f2de))
* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260720091843-3eef36eaaa28 ([#100](https://github.com/Lullabot/sandbar/issues/100)) ([93a092c](https://github.com/Lullabot/sandbar/commit/93a092cdfe4a337095142c67607ecf87e61ac86b))
* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260727090823-41c9e6be3365 ([#115](https://github.com/Lullabot/sandbar/issues/115)) ([a93c49d](https://github.com/Lullabot/sandbar/commit/a93c49d598a2b7b77bb2d855b7f56133be0093e2))
* **provider,pve:** collision-safe clones, exact resize, graceful snapshot stop ([920073d](https://github.com/Lullabot/sandbar/commit/920073d597c32d36a38b5fdf7705562c255b119c))
* **provider:** offer Proxmox guests only the cloud-init key ([2fc9310](https://github.com/Lullabot/sandbar/commit/2fc9310f28106e9597fe466f7b2e980dea279445))
* **proxmox:** accept ephemeral guest host keys so provisioning ssh never hangs ([ddabaad](https://github.com/Lullabot/sandbar/commit/ddabaadf4e60146b79119bd31a848003fd9ed270))
* **proxmox:** create VMs with cpu=host so Claude Code install doesn't livelock ([0297592](https://github.com/Lullabot/sandbar/commit/0297592a42a53e70811c6801e99d6c59146300e5))
* **proxmox:** refuse a guest address two VMs both claim ([75f3496](https://github.com/Lullabot/sandbar/commit/75f349679955cbd2d6e342117c25da4d29a19c1d))
* **proxmox:** reset the template's machine identity so clones get distinct DHCP leases ([04d18b2](https://github.com/Lullabot/sandbar/commit/04d18b2b695c75a750b35750add0e9247b60c383))
* **proxmox:** retry base bootstrap apt until first-boot apt releases the lock ([2402a93](https://github.com/Lullabot/sandbar/commit/2402a93c41f5da55fcab4620026d37f95ac682cb))
* **ssh,lima,proxmox:** stop reporting a held-pipe success as WaitDelay failure ([d20da7f](https://github.com/Lullabot/sandbar/commit/d20da7f5d09a2dd7f8401396fb78a09d64a9c9ed))
* **ssh:** keep long provisioning sessions alive, and log the transport on demand ([de82a36](https://github.com/Lullabot/sandbar/commit/de82a36e921fc8fee36275c13a9b1e9683d24411))
* **test:** make PROXMOX_E2E_IMAGE optional and expand ~ in the Proxmox e2e suite ([217d47a](https://github.com/Lullabot/sandbar/commit/217d47a6d30d100f95c2039eff44f5419b368a8c))
* **ui,ansible:** stop the board's guest probes from piling up inside a VM ([d56a5d7](https://github.com/Lullabot/sandbar/commit/d56a5d75ae01d533f0b65b33a2948dac1a57b86f))
* **ui,provider:** stop the Proxmox profile form from losing fields ([6cc0768](https://github.com/Lullabot/sandbar/commit/6cc07683497fe0ad5fdaecd37a2508c5e15e10fd))
* **ui,proxmox:** stop drawing PVE's provisioned size as a full disk gauge ([981c49d](https://github.com/Lullabot/sandbar/commit/981c49d0c13c2ab4d95a09925a72f9c804358cf7))
* **ui:** let a copy inside a VM reach the host clipboard ([dd7cdb5](https://github.com/Lullabot/sandbar/commit/dd7cdb59d36e6226858114009ce6408b607fc0da))
* **ui:** refuse a Proxmox profile with no storage or bridge ([01ca224](https://github.com/Lullabot/sandbar/commit/01ca2249ebfca5645aca8de7f2c045d256a94b42))
* **ui:** stop a suspended board replaying its backlog on detach ([6c68cc6](https://github.com/Lullabot/sandbar/commit/6c68cc68430759000209774b6addbd94303dd96f))
* **ui:** stop announcing the guest loop's scheduled exit as a lost connection ([ac0893e](https://github.com/Lullabot/sandbar/commit/ac0893ec1848920de262c95e08123c51e7e15904))
* **ui:** surface provision/transfer failures in the Messages log ([a71a41a](https://github.com/Lullabot/sandbar/commit/a71a41ac5f2f53d99f968725a75b133dc9ab691b))
* **ui:** wrap long Messages-pane entries instead of truncating them ([6b87853](https://github.com/Lullabot/sandbar/commit/6b87853884dd08d7757f3d22b02137171e022448))

## [0.8.0](https://github.com/Lullabot/sandbar/compare/v0.7.0...v0.8.0) (2026-07-20)


### Features

* **land:** add checkout registry and host gh adapter ([61660ea](https://github.com/Lullabot/sandbar/commit/61660eabe4834e975a6f52b1af46f25a0a1aef27))
* **land:** commit and push an at-risk checkout from the Landing pane ([1d7cb7d](https://github.com/Lullabot/sandbar/commit/1d7cb7d6b1fc53b4764852a727001ab8364a6c82))
* **land:** Landing pane PR cockpit ([484dc10](https://github.com/Lullabot/sandbar/commit/484dc106d0d1406e6692d791324a9d04ccb6fa6a))
* **land:** re-read a running VM's checkouts before confirming delete ([874460e](https://github.com/Lullabot/sandbar/commit/874460e3646fc634479303210ece85e9cd3126d1))
* **land:** rebind l=land, L=log ([d6127c2](https://github.com/Lullabot/sandbar/commit/d6127c2dbbb0c5a17f2e5126ab51fb595983470d))
* **land:** show scan age, add r to rescan, and stop the pane overstating what it knows ([5fd34ab](https://github.com/Lullabot/sandbar/commit/5fd34abce5d65f919c4aed0fc7687535ad0661f8))
* **land:** support the 1Password gh shell plugin ([1a26be6](https://github.com/Lullabot/sandbar/commit/1a26be6a856ed1748244e8c2730740e46f6271fd))
* **land:** sweep parser, unlanded-work badge, delete guard ([ec91c03](https://github.com/Lullabot/sandbar/commit/ec91c03dc90f9fc45fde3614dec8d8747fe483bc))
* **land:** sweep runtime + sand land CLI ([08e7778](https://github.com/Lullabot/sandbar/commit/08e7778aa8af8b8566b3365322f4db95d4bc6618))
* **land:** wire checkout registry into the TUI model ([82f8480](https://github.com/Lullabot/sandbar/commit/82f84807d836e9fe3195d653050a79fbf467e9cf))
* support a single managed fleet of VMs ([#81](https://github.com/Lullabot/sandbar/issues/81)) ([8f84dc8](https://github.com/Lullabot/sandbar/commit/8f84dc8fbaed813bc7508a0e52990d45a3d5479d))


### Bug Fixes

* **land:** correct tile footer border, right-align badge, stop false actionable ([e11a6df](https://github.com/Lullabot/sandbar/commit/e11a6df6a59f0a0d25db0a0e574d06a1dc6a6671))
* **land:** warn on never-pushed branches at delete; test the sweep for real ([2d17020](https://github.com/Lullabot/sandbar/commit/2d17020e91739d2f0f0d9043534a943adf4f4331))

## [0.7.0](https://github.com/Lullabot/sandbar/compare/v0.6.0...v0.7.0) (2026-07-17)


### Features

* **codex:** add opt-in OpenAI Codex toolset tool (provisioning + CLI) ([a578e04](https://github.com/Lullabot/sandbar/commit/a578e04e7678bb8ea9cf6bb8d3ef5661d0311caa))
* **codex:** surface the Codex toolset in the TUI and docs ([e76aafd](https://github.com/Lullabot/sandbar/commit/e76aafdb70e716752e7f0d898f95b6e43394bc5d))
* support image pasting ([#80](https://github.com/Lullabot/sandbar/issues/80)) ([46ff575](https://github.com/Lullabot/sandbar/commit/46ff5753708818ba76b2d688072a58b1a5830abd))
* **user:** enable tmux focus-events in the guest ~/.tmux.conf ([#79](https://github.com/Lullabot/sandbar/issues/79)) ([229cce5](https://github.com/Lullabot/sandbar/commit/229cce5f321dfdc7f0a15292b40ec5cab14efb15))


### Bug Fixes

* **claude-code:** load direnv exports into Claude Code sessions ([#71](https://github.com/Lullabot/sandbar/issues/71)) ([c10a84d](https://github.com/Lullabot/sandbar/commit/c10a84ddfd07fad1218fd9e2321f27d4f6fcac4d))
* **provision:** seed hasCompletedOnboarding so first claude launch honors bypass permissions ([#73](https://github.com/Lullabot/sandbar/issues/73)) ([2cf6884](https://github.com/Lullabot/sandbar/commit/2cf688441d5a8c6a017218fa0247216d568a7823))
* **provision:** stop the profile_tasks warning on default base builds ([0d8244e](https://github.com/Lullabot/sandbar/commit/0d8244e0513c1e9d111815133be3b861e4a69c74))

## [0.6.0](https://github.com/Lullabot/sandbar/compare/v0.5.0...v0.6.0) (2026-07-16)


### Features

* **cli:** sand create --profile and cross-profile sand shell ([b16c111](https://github.com/Lullabot/sandbar/commit/b16c11141ec13bd3bafd4f4dcbf112b61e320bba))
* **fleet:** profile-driven fleet builder + scope-qualified VM identity ([3891c74](https://github.com/Lullabot/sandbar/commit/3891c74cb95f15b44bdbf81385503abf7ed98c9d))
* **lima:** multiplex remote ssh over a shared ControlMaster connection ([9be5d41](https://github.com/Lullabot/sandbar/commit/9be5d417b42d20142bd87346bafad0712e19c144))
* **profiles:** profiles store, secrets connection-scope migration, per-op provision host-access ([3d4aeae](https://github.com/Lullabot/sandbar/commit/3d4aeae79de90a798cff9768a8302ccd7fc08d68))
* **ui,registry:** tile provenance + per-profile status bands; registry (scope,name) re-key ([5950654](https://github.com/Lullabot/sandbar/commit/595065430648ee0c895282593a2c04b38d30f98e))
* **ui:** amber ⚠ for low hosts in the status bands, warn-styled messages, guest-true disk gauges ([f856386](https://github.com/Lullabot/sandbar/commit/f856386dd275baae9ceafd1f7c3ae2e4dd557a94))
* **ui:** async per-profile fleet model ([2c49486](https://github.com/Lullabot/sandbar/commit/2c494861a6cfa3c44aeb421f18d3b70ba83f820e))
* **ui:** log connection lifecycle to the session Messages list ([660866f](https://github.com/Lullabot/sandbar/commit/660866f1b3d74e3bf26c6b54d9cd398c275aa787))
* **ui:** profile management screen + create-form profile selector ([37db3a8](https://github.com/Lullabot/sandbar/commit/37db3a831692013723e6748bf3e805a2a694d718))
* **ui:** raise the low-free warning threshold from 5% to 10% ([6a3e7d3](https://github.com/Lullabot/sandbar/commit/6a3e7d352692bc7d527790288d7a58a198a881be))
* **ui:** warn at &lt;5% free host memory/disk and flag starved VM tiles ([005181e](https://github.com/Lullabot/sandbar/commit/005181eb033bbde8f7d2c0139c99ce5265a32589))


### Bug Fixes

* **deps:** update module github.com/charmbracelet/x/exp/teatest/v2 to v2.0.0-20260713092006-0d683c34c74b ([#63](https://github.com/Lullabot/sandbar/issues/63)) ([77dd2d2](https://github.com/Lullabot/sandbar/commit/77dd2d2715e2c8c9429ee8fa94c78a81616beb39))
* **ui,profiles,cli:** address high-effort review findings on the profiles fleet ([01b653c](https://github.com/Lullabot/sandbar/commit/01b653cd9cf9117dd93df868841df3bf71b659d1))
* **ui:** stop repeating the active host's stats above the per-profile bands ([37cee99](https://github.com/Lullabot/sandbar/commit/37cee9974f4385ef2d9b3b17b3819a3c55143ec8))

## [0.5.0](https://github.com/Lullabot/sandbar/compare/v0.4.1...v0.5.0) (2026-07-15)


### Features

* install GitLab and drupal.org CLIs ([#50](https://github.com/Lullabot/sandbar/issues/50)) ([32ccf73](https://github.com/Lullabot/sandbar/commit/32ccf7317e3cf30a51bf1f1c18f8edaefe5798dc))
* **provider:** add the Provider interface and local Lima provider (plan 15 phase 2) ([bb814d4](https://github.com/Lullabot/sandbar/commit/bb814d446187aad90c1d3d0b864ddf37fd6a4af1))
* **provider:** remote Lima over SSH provider (plan 15 phase 4) ([aa5e670](https://github.com/Lullabot/sandbar/commit/aa5e670f000664605868c63c1f1bdd493496eaae))
* **registry,provider:** provider-aware registry + provider selection (plan 15 phase 3b) ([4a056d3](https://github.com/Lullabot/sandbar/commit/4a056d3a71d724fa32680d9378d6e7109e449bf9))
* **shell:** forward host COLORTERM into the guest tmux session ([#57](https://github.com/Lullabot/sandbar/issues/57)) ([1db98e5](https://github.com/Lullabot/sandbar/commit/1db98e5f91929e40ca53141bc1f661de21e37a80))


### Bug Fixes

* **lima:** filter scp's SFTP-mode -v banner from copy output ([b4c59ff](https://github.com/Lullabot/sandbar/commit/b4c59ffa30a224677c5fa947ca69a848aca2e003))
* **provider,ui:** board header shows the REMOTE host's cpu/mem/disk ([818394c](https://github.com/Lullabot/sandbar/commit/818394c7155e7d75cde67e8195185f427bf06213))
* **provider,ui:** default a remote VM's user to the remote host + connecting interstitial ([f73c29c](https://github.com/Lullabot/sandbar/commit/f73c29ca61d6297716a405418b96cbf896a32371))
* **provider:** address high-effort review findings on the remote provider ([9a68421](https://github.com/Lullabot/sandbar/commit/9a684216a6ff03f2ec075432e635cfdbb9da1db2))
* **provider:** make remote base creation work (overlay + playbook on the remote host) ([59118a0](https://github.com/Lullabot/sandbar/commit/59118a08e06a33824d6fa4f625099855cf96640c))
* **provider:** thread host COLORTERM through provider AttachArgv (rebase onto [#57](https://github.com/Lullabot/sandbar/issues/57)) ([8c070f1](https://github.com/Lullabot/sandbar/commit/8c070f182ed88fb0b2563ed32074b290b0651f70))
* **ui,provider:** board tiles sample the REMOTE host's disk (and stat works on macOS) ([69b3a2c](https://github.com/Lullabot/sandbar/commit/69b3a2c0ccf1766cd46d7571f08f4ccafca51313))
* **ui:** create-form cpu/memory defaults scale to the REMOTE host ([d4923db](https://github.com/Lullabot/sandbar/commit/d4923db2d934a0dfd7c9c5b478044eef367909ca))
* **ui:** show what a file transfer is copying (remote gives no scp progress) ([62ce169](https://github.com/Lullabot/sandbar/commit/62ce1698c1bd93c3e49eff101a86e57dfa43454c))

## [0.4.1](https://github.com/Lullabot/sandbar/compare/v0.4.0...v0.4.1) (2026-07-15)


### Bug Fixes

* **tmux:** raise guest escape-time to 10ms for WAN transports ([70952fc](https://github.com/Lullabot/sandbar/commit/70952fc8650855f1128a25f28b1d367702debcbc))
* **tui:** lift the dimmest greys to a readable contrast floor ([7d1c787](https://github.com/Lullabot/sandbar/commit/7d1c787eded45bf15c4904ea0c1001bbe54db99b))

## [0.4.0](https://github.com/Lullabot/sandbar/compare/v0.3.0...v0.4.0) (2026-07-14)


### ⚠ BREAKING CHANGES

* **shell:** S now lands you in tmux (prefix C-a), not a bare shell. Closing the terminal detaches instead of ending the session. There is no --no-tmux escape hatch, by decision.

### Features

* **lima:** add the guest tmux attach-command builder ([78a8eef](https://github.com/Lullabot/sandbar/commit/78a8eefb1c2658ce3c6efece7c8c196d613d3645))
* **provision:** add per-phase timings and enable ansible task profiling ([6bd73dd](https://github.com/Lullabot/sandbar/commit/6bd73dd0a949c57cc34c53342bdf92347876c757))
* **provision:** base tool-set, 30-day self-refresh, and a host apt cache ([b447afa](https://github.com/Lullabot/sandbar/commit/b447afa4e37cd5a5b270076ff1b27a32798bfe8f))
* **provision:** bootstrap ansible-core and stamp the base by playbook content ([9e86b4f](https://github.com/Lullabot/sandbar/commit/9e86b4f196385eb974b022c76c634b530c3f873e))
* **provision:** one apt transaction, and in-place base re-apply under the lock ([0ad221f](https://github.com/Lullabot/sandbar/commit/0ad221fd295cb25fa3d0546ce6da468e3ecba9ac))
* **shell:** attach both entrypoints to the guest's persistent tmux session ([e09c365](https://github.com/Lullabot/sandbar/commit/e09c365e93c2e49693bb2bdd0122bb75ad520ebd))
* **toolset:** default the tool-set to what the base was actually built with ([36fda44](https://github.com/Lullabot/sandbar/commit/36fda44b74ef53a7e90aab3f6cf1ccf252ce080b))
* **toolset:** make Claude Code optional, like the other dev tooling ([67c7baf](https://github.com/Lullabot/sandbar/commit/67c7baf59e0635d71a41eab0a5acdf5d2d43bf99))
* **ui,provision,ci:** tool-set toggles, conditional bounce, and a CI reuse path ([79998f5](https://github.com/Lullabot/sandbar/commit/79998f580ec7ad76c10b14c472d1e6745ca4ef53))
* **ui:** enter does the obvious thing for the tile it is on ([c6370a8](https://github.com/Lullabot/sandbar/commit/c6370a872b176886eefc3c4a138f8fe761632375))
* **ui:** frame the messages strip in a titled "Messages" box ([e2a5d84](https://github.com/Lullabot/sandbar/commit/e2a5d84617ff74155159a1dc3ca3180104162857))
* **ui:** move the Messages box below the tiles ([8cb6f2c](https://github.com/Lullabot/sandbar/commit/8cb6f2c80ceabeec8040dfba8d136ffefb4b52e5))
* **ui:** the Messages box shows up to 10 lines ([4897cd2](https://github.com/Lullabot/sandbar/commit/4897cd2d6ff545546975597224e1a140fb43c1e7))


### Bug Fixes

* **lima:** drop ssh debug chatter from copy output ([e5edf2e](https://github.com/Lullabot/sandbar/commit/e5edf2e46008bc419ca3481b307c0004eac4543a))
* **provision,ui,ci:** nine defects from the high-effort review of this branch ([926c8d9](https://github.com/Lullabot/sandbar/commit/926c8d99767625792f185f6df9be5aa88ffc3f32))
* **provision:** a cancelled create cleans up the VM it half-created ([184e33e](https://github.com/Lullabot/sandbar/commit/184e33ea0e40340bc0da58794fef7df2edc61ebf))
* **provision:** install python3-passlib, or the user role can't hash a password ([75be96f](https://github.com/Lullabot/sandbar/commit/75be96f40fd4d3625044867c973d0b235d66806c))
* **provision:** pass --no-install-recommends, or ansible-core drags the bundle back ([00e5e52](https://github.com/Lullabot/sandbar/commit/00e5e52da475a30ed5dd1222d4353af297b1920b))
* **shell:** `sand shell` works while another VM is being created ([a45e00a](https://github.com/Lullabot/sandbar/commit/a45e00a49faa601f2d1c7031b6ed72a32b2167c1))
* **ui:** a cancelled build whose VM was cleaned up leaves no tile ([4b7483f](https://github.com/Lullabot/sandbar/commit/4b7483f2a36cad1feab1910064adc46ab97fb3b3))
* **ui:** line the Messages box up with the tiles ([9b1bf0f](https://github.com/Lullabot/sandbar/commit/9b1bf0f0b48678d5996f2820da2bc72219e629aa))
* **ui:** stop printing every message twice on the board ([e30c5b8](https://github.com/Lullabot/sandbar/commit/e30c5b87b8472a5aa2d782fbf96e297817612bb7))
* **ui:** the log box lost its right-hand border to a clip ([6efae08](https://github.com/Lullabot/sandbar/commit/6efae082fd3da4a0a3a302900e5f5897ac128cdb))


### Performance Improvements

* **base:** install with recommends off, and name the toolchain explicitly ([c44e192](https://github.com/Lullabot/sandbar/commit/c44e1920d6bea253e55e7214767bcc5879ec0eeb))
* **overlay:** switch off Lima's containerd — ~19s per boot, ~575MB per base ([70b341a](https://github.com/Lullabot/sandbar/commit/70b341a8953a71a41f1165feb79a8db996207ff9))

## [0.3.0](https://github.com/Lullabot/sandbar/compare/v0.2.0...v0.3.0) (2026-07-13)


### Features

* **tui:** board chrome — header, messages ring, state-gated footer, refresh tick ([819177d](https://github.com/Lullabot/sandbar/commit/819177d04a42ab3e1af7732b9e3294695814310f))
* **tui:** command registry, layout classifier, job registry, guest heartbeat ([7f04be5](https://github.com/Lullabot/sandbar/commit/7f04be576f6e372df59dbbab2af99e21a5568987))
* **tui:** delete the VM screen; the tile carries the core count ([6257d84](https://github.com/Lullabot/sandbar/commit/6257d84053b7c969ac6930a11511649d2df7a331))
* **tui:** live host readout, a selectable empty slot, and steady gauges ([5c90d52](https://github.com/Lullabot/sandbar/commit/5c90d524e11b390d08848f80c7fbbd6625810d13))
* **tui:** replace the table list with the tile board ([2afc1c3](https://github.com/Lullabot/sandbar/commit/2afc1c35d188e9864e9e73eca01a5816aec71263))
* **tui:** show the build, wrap the footer, and add a ? keys screen ([11343ef](https://github.com/Lullabot/sandbar/commit/11343ef2f2804231a0413c0f9b7274f061312dcf))
* **tui:** the header's cpu is a percentage of the whole host ([8bdae6e](https://github.com/Lullabot/sandbar/commit/8bdae6eca42c02b5b594dad0affe81d4753ef6ac))
* **tui:** the tile — derived status, honest gauges, exception-only fields ([6d5c289](https://github.com/Lullabot/sandbar/commit/6d5c289b031b55e126a5615f79123cf74497b4c1))


### Bug Fixes

* close the races the last review's fixes left open ([e8701de](https://github.com/Lullabot/sandbar/commit/e8701ded01819487d31c4d5a51f19848fcc22b6b))
* **lima:** pin the copy backend so files land where the user put them ([67708a5](https://github.com/Lullabot/sandbar/commit/67708a59652e6ba364ec05546fa228ebde8b6607))
* **lima:** survive limactl list failing while an instance is cloned or deleted ([19cc742](https://github.com/Lullabot/sandbar/commit/19cc742585da5d81b7c40cb4eb6c491b2f3aad0c))
* **provision:** serialize base-image preparation with a file lock ([d7507fd](https://github.com/Lullabot/sandbar/commit/d7507fdc575fa8e7fbc199a94d12dbbb0d9b92d5))
* **test:** pin the host probes for every teatest golden, not just some ([44bff14](https://github.com/Lullabot/sandbar/commit/44bff1466d6cb687bdf2824837efd4612eabd185))
* **test:** stop the unit suite writing the developer's real ~/.lima ([53fd1f4](https://github.com/Lullabot/sandbar/commit/53fd1f42c8b314eb3ae49380748e05a13b21b06f))
* **test:** wait on the screen a TUI test navigated to, not on text the renderer reused ([6cac3c0](https://github.com/Lullabot/sandbar/commit/6cac3c089730a41b6a6058dde8a2c017677ade7e))
* **tui:** a build streams onto its tile instead of seizing the terminal ([792b7a6](https://github.com/Lullabot/sandbar/commit/792b7a6e1897d22bd9780c49ddbd72ff3643300d))
* **tui:** keep the gauges live when the terminal loses focus ([1e6d524](https://github.com/Lullabot/sandbar/commit/1e6d524dda0a47dd7eafceb7fabaf66549c8d356))
* **tui:** re-gate the verbs the build freeze used to protect ([abbe0d9](https://github.com/Lullabot/sandbar/commit/abbe0d93c2a2ccefb92b9438ae913d83a2ab3621))
* **tui:** stop a file copy from flipping a failed build's tile back to green ([d1a3001](https://github.com/Lullabot/sandbar/commit/d1a3001a6993a014130041f4c3e6fa02e57621de))
* **user:** enable systemd linger so detached tmux survives logout ([a13b2b0](https://github.com/Lullabot/sandbar/commit/a13b2b0a58b8e912a47e22e7ec7e1b4e66ae8966))

## [0.2.0](https://github.com/Lullabot/sandbar/compare/v0.1.0...v0.2.0) (2026-07-12)


### Features

* **secrets:** git-credential wiring for recognized forge tokens ([ad8f47f](https://github.com/Lullabot/sandbar/commit/ad8f47f380d96c38fe03d1ac9f791493bb191949))
* **secrets:** scope-aware delivery and TUI editor ([194bf1b](https://github.com/Lullabot/sandbar/commit/194bf1bc030bc235d1cc5237062ab16abfaf1889))
* **secrets:** scope-aware store schema v2 with v1 migration ([1517ee6](https://github.com/Lullabot/sandbar/commit/1517ee68ebdca1ca7219516371867eac4dd61bbf))


### Bug Fixes

* **create:** wrap long form help and warnings to the terminal width ([02f18a8](https://github.com/Lullabot/sandbar/commit/02f18a809b94218a3cb9363f5760d4923f679a2a))
* **reset:** keep stderr out of the staged tar archive ([ccd07d6](https://github.com/Lullabot/sandbar/commit/ccd07d666c0d1da5be6f7e5f36712d2f99ffe39b))
* **reset:** signal a saved GitHub token with a masked placeholder ([765b2ab](https://github.com/Lullabot/sandbar/commit/765b2abb461f39b58a3903f968e72a45d00e591d))
* **secrets:** focus the editor on open so keystrokes register ([b10a42c](https://github.com/Lullabot/sandbar/commit/b10a42c6f334637520b8ee19aa10b3812a981ae3))
* **secrets:** reflow editor guidance so the view fits the terminal ([b53e97b](https://github.com/Lullabot/sandbar/commit/b53e97b67d188a56c6c944b6b938d81e67a27acc))
* **tui:** show a live spinner during stop-all and detail actions ([2062b77](https://github.com/Lullabot/sandbar/commit/2062b77ec1f3a92d80232750f50c1667a24439ac))

## 0.1.0 (2026-07-12)


### Features

* add direnv support and document per-directory GitHub tokens ([bf294c4](https://github.com/Lullabot/sandbar/commit/bf294c4fa382d83db11b13febfc5abfe8cca42ca))
* add new-vm.sh to spin up Lima VMs in one command ([30676d3](https://github.com/Lullabot/sandbar/commit/30676d338afffbdb0f4dc13ea66e196f0fca1eb6))
* add optional Claude Code webhook notification hooks ([#13](https://github.com/Lullabot/sandbar/issues/13)) ([728366b](https://github.com/Lullabot/sandbar/commit/728366b2841c3f7583fb71d9a33869cc331a818f))
* add project role to clone an initial repo on provision ([62c5789](https://github.com/Lullabot/sandbar/commit/62c5789e4a6d73a47fe38e424b6e3e2909fb064a))
* automatically recreate base images ([d57f72f](https://github.com/Lullabot/sandbar/commit/d57f72f52bfa6a8ec67c7af4d44852a4220cd44e))
* **base:** accept COLORTERM over SSH for truecolor in the VM ([a8f39a8](https://github.com/Lullabot/sandbar/commit/a8f39a81648c50203e033433f99835f537b9a230))
* **base:** install ncurses-term for non-xterm terminfo ([2d1bb1b](https://github.com/Lullabot/sandbar/commit/2d1bb1b29a2af54dba79d0e029c56514562501ac))
* **claude-code:** default the in-VM Claude Code theme to auto ([960b8b1](https://github.com/Lullabot/sandbar/commit/960b8b1bf1c8370bc2ea3bb1d82ce9f304b39b77))
* **claude-code:** enable remote control at startup by default ([1267958](https://github.com/Lullabot/sandbar/commit/12679586cdf8dcfdbc94dd9602be1c79b4cda378))
* configure direnv to load .env files and update docs ([d82bc02](https://github.com/Lullabot/sandbar/commit/d82bc02be124d6bdc45efaedfce9064e37755a44))
* drop SSH authorized_keys URL support ([2b0f40b](https://github.com/Lullabot/sandbar/commit/2b0f40b02ef93227af55b5e2778643e7e632144a))
* dynamically resolve user home directory instead of assuming /home/&lt;username&gt; ([#5](https://github.com/Lullabot/sandbar/issues/5)) ([fd7d4e2](https://github.com/Lullabot/sandbar/commit/fd7d4e25494f3810d4958bab7c81396cd82d21bf))
* genericize GitHub org setup with github-org-setup script ([#11](https://github.com/Lullabot/sandbar/issues/11)) ([86bdcf8](https://github.com/Lullabot/sandbar/commit/86bdcf81cd6f613dad20fc9efc14754441d13cf5))
* install gh CLI and configure git HTTPS auth via PAT ([#4](https://github.com/Lullabot/sandbar/issues/4)) ([cb0f708](https://github.com/Lullabot/sandbar/commit/cb0f708eeca9c6f4e3cf120c47c8d51c3ef614b4))
* install jq and yq by default ([#9](https://github.com/Lullabot/sandbar/issues/9)) ([763ae03](https://github.com/Lullabot/sandbar/commit/763ae03b6e97bd5cfb8a86b689774eda0c76bf75))
* install Node.js from NodeSource instead of Debian repositories ([#10](https://github.com/Lullabot/sandbar/issues/10)) ([cc48f89](https://github.com/Lullabot/sandbar/commit/cc48f896f83aeed9c92d13adec240cf845041629))
* make Docker registry proxy setup optional (off by default) ([#12](https://github.com/Lullabot/sandbar/issues/12)) ([0b7e675](https://github.com/Lullabot/sandbar/commit/0b7e67595e948848e4b1c1bec73f8b89c53e84c7))
* make primary system user configurable via `user_name` variable ([#2](https://github.com/Lullabot/sandbar/issues/2)) ([c59174b](https://github.com/Lullabot/sandbar/commit/c59174b8b7d8f3491b118d3d8eec02cab155188d))
* mark onboarding as completed ([4968973](https://github.com/Lullabot/sandbar/commit/4968973dae79658475b7577077ec3f380e03ceb4))
* **new-vm:** build a base image once and clone each VM from it ([29bc838](https://github.com/Lullabot/sandbar/commit/29bc838e9874c3b94669e23c6ad4f7c90719b09f))
* **new-vm:** guard against reusing an existing instance's baked config ([610ae4d](https://github.com/Lullabot/sandbar/commit/610ae4dd58d4643ce393e9f47fba661cfb538a1e))
* **new-vm:** prompt for disk size, registry proxy, and initial clone ([167ac32](https://github.com/Lullabot/sandbar/commit/167ac32bad607f1a000aef2746247a158eadf102))
* **new-vm:** provision once instead of on every boot ([51e6332](https://github.com/Lullabot/sandbar/commit/51e6332c319b4ffedfae17eaf4bb7b847644396d))
* **new-vm:** surface provisioning failures instead of failing silently ([a16bed7](https://github.com/Lullabot/sandbar/commit/a16bed780cc1f0ff686c6c7ec664253b3c9376d6))
* **playbook:** split provisioning into base/finalize phases ([0122371](https://github.com/Lullabot/sandbar/commit/0122371c1ef2f630bda5f282cd3539f6221a121b))
* provision CLAUDE_CODE_OAUTH_TOKEN for headless auth ([#15](https://github.com/Lullabot/sandbar/issues/15)) ([7824bda](https://github.com/Lullabot/sandbar/commit/7824bda6daf3423b712041111cd079ff88534226))
* **registry:** move data dir to sandbar with a migrate-then-cleanup ([3658fa5](https://github.com/Lullabot/sandbar/commit/3658fa516952d1bacf1f8b9f4675094f6070e07c))
* **release:** GoReleaser + Homebrew tap, and migrate CI to the sand binary ([5ce56e1](https://github.com/Lullabot/sandbar/commit/5ce56e156f9b87dd406d2d23d51cc392f982d962))
* remove Claude Code OAuth token support ([efe2f69](https://github.com/Lullabot/sandbar/commit/efe2f6990a88cd86c8364909c84edf3b3617cbaf))
* remove GitHub organization support ([3e6f37d](https://github.com/Lullabot/sandbar/commit/3e6f37d68545cc104c3be2529c1b0a11abf78b0f))
* remove webhook notification support ([c2f2df4](https://github.com/Lullabot/sandbar/commit/c2f2df4ad8d67c86d9cb2d58aeea06ce75f58298))
* **samba:** tune smb.conf for macOS clients via vfs_fruit ([#14](https://github.com/Lullabot/sandbar/issues/14)) ([6444a26](https://github.com/Lullabot/sandbar/commit/6444a26dc494f13017e53a0298d28e910d35e0a6))
* **sand:** drop no-op -y/-yes flags, document required flags ([a7e03da](https://github.com/Lullabot/sandbar/commit/a7e03daa83193714ca8ccb457b8bed409e530df2))
* **sand:** embed the playbook and add a headless `sand create` ([8354431](https://github.com/Lullabot/sandbar/commit/8354431ed72585300b582a93abf61ad8b7ef6a4f))
* **sand:** make --git-name/--git-email optional, fall back to host git config ([86019cb](https://github.com/Lullabot/sandbar/commit/86019cbc0f3a0f7b4422fbedd8b7d6e941222e88))
* **secrets:** apply on set + source env from profile and bashrc ([9344649](https://github.com/Lullabot/sandbar/commit/934464939969738a99a1eeb0bc801bfe9ec47fca))
* **secrets:** edit/delete in TUI, rm auto-applies, role purges on removal ([8d20a0a](https://github.com/Lullabot/sandbar/commit/8d20a0ac73f53f5a9fe6520e35ca34c03415a825))
* **secrets:** host secrets store + VM rendering role (plan-11 phase 1) ([8b11d10](https://github.com/Lullabot/sandbar/commit/8b11d10a02f646c3701af89d09a41ebf8757f42d))
* **secrets:** sand secret CLI + provisioning integration (plan-11 phase 2) ([a01a627](https://github.com/Lullabot/sandbar/commit/a01a6272479dd8723416d60eafb994aab3acde52))
* **secrets:** sand secret sync for live re-render (plan-11 phase 3) ([4f9293b](https://github.com/Lullabot/sandbar/commit/4f9293b9a58d5c571f645d1ed77d91bae6aa63c0))
* **secrets:** TUI secrets panel + gated e2e tests (plan-11 phase 4) ([06ce9d0](https://github.com/Lullabot/sandbar/commit/06ce9d01669c019df37acbd2bb8d1b1f84ae4be8))
* skip the Samba role in the Lima flow ([df22523](https://github.com/Lullabot/sandbar/commit/df22523462af9bb7932cfe3c8c0bed3d5a2b6770))
* **strikethroo:** right-size per-task model and effort tiers ([6c7b060](https://github.com/Lullabot/sandbar/commit/6c7b0604cac8e6f34804d56c2abef8cb12176284))
* **tui:** add Bubble Tea CRUD UI and claude-vm entry point ([a993f13](https://github.com/Lullabot/sandbar/commit/a993f13443cc32bd7092a5075bfb63e4255fadf8))
* **tui:** add file-transfer foundations (Copy, DirLister, dest prompt) ([5defe95](https://github.com/Lullabot/sandbar/commit/5defe95a03511b45160a5e37bf04dc5c69780181))
* **tui:** add limactl client and Runner abstraction ([cc813c2](https://github.com/Lullabot/sandbar/commit/cc813c260f9343e75b46492be0d880e47e4a7059))
* **tui:** add name search and disk-usage helper (plan 05 phase 1) ([1055db5](https://github.com/Lullabot/sandbar/commit/1055db58837ac3496a2567d2b2e21b07c24cfc22))
* **tui:** add Reset orchestration with optional preserve (phase 2) ([d868651](https://github.com/Lullabot/sandbar/commit/d86865181652a68ef8b779643f73ac10199e7dda))
* **tui:** add reusable file browser + gated copy e2e test ([b471f45](https://github.com/Lullabot/sandbar/commit/b471f450df02892969da53853162e2b678caf847))
* **tui:** cap default memory at half host RAM and warn on disk overflow ([6c1c910](https://github.com/Lullabot/sandbar/commit/6c1c9102ab37798b62b738b7107babdbf8435666))
* **tui:** create-form UX — field nav, info, GitHub labels; mark base image ([90a453c](https://github.com/Lullabot/sandbar/commit/90a453cbb7a7ed190123cbd6f090e617f2687559))
* **tui:** directory autocomplete for the transfer destination ([9862e2c](https://github.com/Lullabot/sandbar/commit/9862e2c37001421914f2e871f802bb2de0bb54c8))
* **tui:** guard destructive ops against non-managed VMs ([2d1e327](https://github.com/Lullabot/sandbar/commit/2d1e32705afa6697e1617f391b9e6c81d22b9cdc))
* **tui:** per-VM sizing + staging helpers for VM reset (phase 1) ([003bc09](https://github.com/Lullabot/sandbar/commit/003bc092d51966110591d323ecfcc40b889d80a9))
* **tui:** port base/clone/finalize orchestration to Go ([23f85b8](https://github.com/Lullabot/sandbar/commit/23f85b82574993f9d6c0c4d57a832609a306f580))
* **tui:** relabel Disk as Max Disk and add real Disk Used column (plan 05 phase 2) ([ccebec5](https://github.com/Lullabot/sandbar/commit/ccebec507e80cbbbfabd1ba272fc54bf936ecb66))
* **tui:** reset flow — pre-filled form, preserve toggles (phase 3) ([b7c71b4](https://github.com/Lullabot/sandbar/commit/b7c71b402c965a855711b945a7874e12ae59428a))
* **tui:** scaffold Go module and VM domain model ([e142765](https://github.com/Lullabot/sandbar/commit/e14276589f145927c16befc495d318ab60b0acf3))
* **tui:** shell into a VM (S) and drop the unused IP field ([d940f01](https://github.com/Lullabot/sandbar/commit/d940f0166dfcebbdd54ef4fd0a5b68fc96282870))
* **tui:** show a spinner while VM lifecycle actions run ([1b10668](https://github.com/Lullabot/sandbar/commit/1b106684fd4fde5ad3ce200a3805c33d3dd026e1))
* **tui:** show memory/disk as human sizes (GiB) in list and detail ([a13d535](https://github.com/Lullabot/sandbar/commit/a13d535118999825e7085cd475baa3b81a2c74d7))
* **tui:** stream VM lifecycle steps and cancel builds with ctrl+c ([2d067d7](https://github.com/Lullabot/sandbar/commit/2d067d70a49046110b35bae388968abb2d015b65))
* **tui:** wire Upload/Download actions and the transfer flow ([b6975b7](https://github.com/Lullabot/sandbar/commit/b6975b7ed9e099a477ef24d28cb1403b47c89d86))


### Bug Fixes

* add ~/.local/bin to PATH in ~/.bashrc after Claude Code install ([#7](https://github.com/Lullabot/sandbar/issues/7)) ([cc8b241](https://github.com/Lullabot/sandbar/commit/cc8b24108bf16f4f3107e9346e8b921894031557))
* add acl package, sort ([6a65a7f](https://github.com/Lullabot/sandbar/commit/6a65a7f4c2fa25155afbae08adf863e7cb368872))
* any-version is now any in cloudflare repo ([94a4766](https://github.com/Lullabot/sandbar/commit/94a4766e9619b7570775f2779266ae04215b6816))
* **ci:** drop removed --yes flag from lima-e2e sand create ([2b4d8c3](https://github.com/Lullabot/sandbar/commit/2b4d8c317633f9b1eb7c02ae08b67536fbc970d7))
* **deps:** update module github.com/charmbracelet/x/ansi to v0.11.7 ([#13](https://github.com/Lullabot/sandbar/issues/13)) ([e86c738](https://github.com/Lullabot/sandbar/commit/e86c738070f6f1f36ed8d39078620f86bd182d92))
* **deps:** update module golang.org/x/sys to v0.47.0 ([#16](https://github.com/Lullabot/sandbar/issues/16)) ([ebb425e](https://github.com/Lullabot/sandbar/commit/ebb425eea01ad37940f32d385b6871edb28e6c8b))
* install gh CLI before configuring GitHub PAT ([#6](https://github.com/Lullabot/sandbar/issues/6)) ([b97388c](https://github.com/Lullabot/sandbar/commit/b97388c3b7cf9e51924c07382c1f4eb7e09a7566))
* **install:** honor --ref in the curl | bash path ([b6fb10d](https://github.com/Lullabot/sandbar/commit/b6fb10da742f9112e70de5d907a38cf54fd8b431))
* **new-vm:** clear error when a flag is missing its value ([1d10815](https://github.com/Lullabot/sandbar/commit/1d10815d4595234248e472961f805ef8b7209fcf))
* **new-vm:** correct ordering of the final summary banner ([3794bb2](https://github.com/Lullabot/sandbar/commit/3794bb2b75f7a7a357189751350bd718c94d01be))
* **new-vm:** don't break apt keyrings with a global umask ([6a4ca82](https://github.com/Lullabot/sandbar/commit/6a4ca8249137c7e518cae4a724abc15e4f151466))
* **new-vm:** make --recreate discoverable over curl|bash ([08acb67](https://github.com/Lullabot/sandbar/commit/08acb6751c2e2254af0e963a4438448a64ff82de))
* **new-vm:** restart the VM after first provision ([a884224](https://github.com/Lullabot/sandbar/commit/a8842246473582001e0ce38bc74dc75b9a428361))
* **new-vm:** simplify language ([fd78c73](https://github.com/Lullabot/sandbar/commit/fd78c73f5b149b7e3445fc4a4787e00c3ec86b34))
* **new-vm:** stop final-message backticks running as commands ([49f52f5](https://github.com/Lullabot/sandbar/commit/49f52f5c3e05acf7a4b918a3d6a0e83d8849b652))
* **new-vm:** validate cpus is a positive integer ([ceeda8c](https://github.com/Lullabot/sandbar/commit/ceeda8c432200cd5b50e11ca76364247019a6ba9))
* prevent tmux from overriding SSH_AUTH_SOCK symlink on attach ([#1](https://github.com/Lullabot/sandbar/issues/1)) ([39af6be](https://github.com/Lullabot/sandbar/commit/39af6be0738a57fb43bdf15b43560f957494787c))
* **project:** strip trailing slash from clone URL before deriving paths ([c7bad77](https://github.com/Lullabot/sandbar/commit/c7bad770926575db8097c38910db3bc6fbe00d46))
* **provision:** sync only the playbook fileset into the guest ([8f6c7ee](https://github.com/Lullabot/sandbar/commit/8f6c7ee697006757363a4568eaece725b096c070))
* replace PII and internal hostnames with placeholders ([0aba978](https://github.com/Lullabot/sandbar/commit/0aba978ff6257d06a8a92df2bf896e4e8fbf8d4e))
* **sand:** default headless create's user to the host username ([9cafced](https://github.com/Lullabot/sandbar/commit/9cafceda2f56842a2a6ff096c4255d48306dc603))
* **secrets:** source global env from ~/.profile; capture guest stdout cleanly ([1e88166](https://github.com/Lullabot/sandbar/commit/1e88166ef67c61df287ddb6c190601ba26c74fcd))
* **tui:** clear pending selection on back-out; keep browser navigable on load error ([3d6d2ee](https://github.com/Lullabot/sandbar/commit/3d6d2eed41f391bf9ba3803459e41fb6dd949963))
* **tui:** clear the browser filter on navigate and select ([92a3215](https://github.com/Lullabot/sandbar/commit/92a3215377a0a76cb10b2608ea0d6d5a14a6950b))
* **tui:** compact the file browser and return to the VM after a transfer ([178f604](https://github.com/Lullabot/sandbar/commit/178f6041c4517dfeee11b5750734a9bad10b56b5))
* **tui:** don't merge limactl stderr into parsed stdout ([e17647e](https://github.com/Lullabot/sandbar/commit/e17647e85c8e6c24c3920aed449c0e1433445dd6))
* **tui:** don't reset the dest autocomplete selection on cursor blink ([25235b1](https://github.com/Lullabot/sandbar/commit/25235b136a7ffe0673a364de4d9f7041c00c57db))
* **tui:** let backspace edit form fields instead of navigating back ([6058f0c](https://github.com/Lullabot/sandbar/commit/6058f0ce745ceb6f7daf53e895e8af7d54f4a570))
* **tui:** nest a directory transfer under the destination ([49afb8d](https://github.com/Lullabot/sandbar/commit/49afb8db14583cee4ed5f56a90edc3987293232d))
* **tui:** read the guest home from cloud-config.yaml, not /home/&lt;user&gt; ([e1bbe5b](https://github.com/Lullabot/sandbar/commit/e1bbe5b5e4f27da9a6ee0b57a29a8a8fe7ec386f))
* **tui:** resolve the guest home from ssh.config, not the host username ([a252fad](https://github.com/Lullabot/sandbar/commit/a252fad967f531bf6fab27a3006721b629e35c7c))
* **tui:** seed create-form defaults and default blank fields like new-vm.sh ([f2a308e](https://github.com/Lullabot/sandbar/commit/f2a308e552db8dca01abf5bdb5e89e244eabde2d))
* **tui:** surface committed search filter and move disk stat off the Update loop ([299f787](https://github.com/Lullabot/sandbar/commit/299f7872c1adbad3f386643dae6815f2241d790b))
* **tui:** wrap streamed provision output to the viewport width ([8c0f2f3](https://github.com/Lullabot/sandbar/commit/8c0f2f35d2e4488c7de938d4cfbeb57a186536bb))
* **user:** restore optional SSH authorized_keys for non-Lima users ([d81b59e](https://github.com/Lullabot/sandbar/commit/d81b59e42acb15ba33ee33e316cfbb45aac50849))
* wrong shell for claude code install ([c5f83c5](https://github.com/Lullabot/sandbar/commit/c5f83c591474d6dcc5524198a81336312af96dd1))
