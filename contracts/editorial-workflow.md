# Editorial reference workflow

This is the milestone 1 target for subsequent implementation, not a declaration that the bootstrap already serves the editorial routes. The disposable `reference` schema in `../db/fixtures/editorial.sql` is never enrolled automatically.

| Action | Anonymous | Editor | Publisher |
|---|---|---|---|
| Read an unrestricted live article | Yes | Yes | Yes |
| Read a restricted article or its draft | No | No | Yes |
| Create/edit an unrestricted draft and preview it | No | Yes | Yes |
| Change public visibility or publish/withdraw an asset | No | No | Yes |
| Edit policies, grant roles, enroll collections | No | No | No (administrator only) |

Read visibility applies equally to list, detail, relation expansion, totals and generated schemas. Anonymous users never see pending corrections, even when they can see the published article. A draft-only identity exists before an article row exists. A stale update returns HTTP 409 without changing either revision.

## Studio states for one article

| Screen | First load / refresh | Ready | Error / recovery |
|---|---|---|---|
| Articles | Shell and search visible; table skeleton only. Keep old rows for same-filter refreshes. | Title link, author and status; selected row opens an independent nonmodal preview. | Inline table retry; slow/failed preview does not affect search or its focus. |
| Draft | Form-sized skeleton on change of article. | Labeled title/body, keyboard author picker, cover selector, save button and unsaved indicator. | Field errors linked to inputs. Conflict shows latest permitted version alongside unsaved input; no automatic overwrite. |
| Review | Diff region loads without hiding editor controls. | Published and draft values labeled explicitly. Publisher confirms a specific revision. | Conflict requires a fresh review. Successful commit announces new published version; close returns focus to trigger. |

Local and R2 profiles differ only in delivery: original public GET returns exact file bytes at the first URL; private previews never use that public route. Publishing requires a ready public cover. Withdrawing the article does not implicitly withdraw its shared cover.
