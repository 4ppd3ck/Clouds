# Clouds Roadmap

This roadmap tracks candidate work for future releases. Items are ordered by
area, not by delivery date; scope and priority may change as Clouds evolves.

## Planned

### Release and installation follow-up

- Publish the local installers in the next release ZIPs and verify that they
  configure command access from zsh, bash, and Windows PowerShell.
- Check release ZIP contents, checksums, and launch behavior for every supported
  operating system and architecture before publishing.

## Recently completed

- Add an Azure provider (`azure`) using `azidentity`'s default credential chain
  and `azure-sdk-for-go`, with `:vm`, `:storage` (containers and blobs,
  including downloads), `:aks`, and `:webapp`, `--subscription` /
  `AZURE_SUBSCRIPTION_ID` support, Connect/Auth guidance, and `--demo` data.
- Add scoped resource actions (`a`) with type-to-confirm prompts for EC2
  start/stop, Cloud Run restart, Azure VM start/stop, and Azure Web App
  restart.
- Add saved views and bookmarks (`b` to save, `B` or `:bookmarks` to open)
  persisted as `bookmark = name|provider|service|filter` lines in the config
  file.
- Add YAML export (`e`) for the current resource list or open detail view,
  written to the download folder.
- Follow logs live from the resource view: `f` on a CloudWatch log group or a
  Cloud Logging log loads the recent lines and then streams new ones as they
  arrive — detach on scroll-up with a `↓ N new` counter, `G` to catch up, long
  messages wrapped under themselves. Both clouds poll on the same shared two-
  second loop, so no new dependencies. `:glogs` now lists the project's logs
  (an "(all logs)" row keeps the project-wide entry view), and the demo catalog
  streams sample lines so the whole flow works without credentials.
- Connect to compute instances from the resource view: ssh to EC2 with a local
  client and user-selected login name/key (key contents are never read or
  stored), AWS Session Manager where the instance and identity are configured
  for it, and `gcloud compute ssh` for Compute Engine VMs. The status bar
  explains exactly why a connection cannot start — no reachable address,
  missing local key, unavailable client, or missing SSM setup.
- Add a Connect/Auth screen with AWS and GCP credential status and recovery
  guidance.
- Let users choose and save the download folder.
- Browse S3 and GCS objects one folder level at a time.
- Allow native terminal text selection by leaving mouse reporting disabled.
- Normalize the displayed version so it has one `v` prefix.
