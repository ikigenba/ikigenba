# Gemini setup conflicts with the home template walk

The accounts `build-spec` run at design commit `93aaa970` could not implement R-WDXG-APVE and R-WF5C-OHM3 together with R-X9BT-ZE1E in `D15-machine.md`.

A valid clone can contain `home/.gemini/settings.json` and omit `home/AGENTS.md`. For a new user whose `.gemini` path is absent after `useradd`, R-X9BT-ZE1E requires the template walk to execute `runuser -u <user> -- mkdir -m 0755 <H>/.gemini`. R-WDXG-APVE does not apply because the walk ran no `tee` for `home/AGENTS.md`. R-WF5C-OHM3 expressly forbids any `mkdir` for that path in this case.

Adding `home/AGENTS.md` still leaves a conflict. The template walk must create the directory at `0755` before it reaches `AGENTS.md`, and the Gemini step must run after the walk. R-WDXG-APVE says only the Gemini step's commands may create the directory. The design prose under “Gemini's link” expressly allows the template walk to create it at `0755` and says the Gemini step reuses it.

The build run treats the design as read-only. Re-mint R-WDXG-APVE and R-WF5C-OHM3 with an explicit allowance for the template walk's `mkdir` under R-X9BT-ZE1E. Keep the dedicated `0700` `mkdir` and the `ln` conditional on that apply having written `home/AGENTS.md`.
