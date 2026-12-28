# Examples

Files to copy, in the platform's own formats. Nothing here is deployed.

| Folder                 | What                                                                                                                                                   |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| [incidents](incidents) | incident snapshots with their truth ([docs/aiops/formats.md](../docs/aiops/formats.md)), a made-up shop with three services: `web`, `cart`, `payments` |

- `incidents/dev/shopfront-bad-release`: cart 1.4.0 is deployed, fails on items without a price, the checkout of `web`
  fails with it, a readiness probe fails, and the rollback ends it. The truth: `cart`, `bad_release`, `rollback`; the
  cart's alert is the cause, the checkout's a symptom; the deploy is guilty, the rollback is not.
- `incidents/dev/shopfront-quiet`: ten quiet minutes. The truth: no incident.

The analyzer's tests read these folders, so a change of the formats shows up as a failing test.
