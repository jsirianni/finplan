# Local browser acceptance checks

## Automated and manual coverage

Run `make browser` from the repository root as described in the [CI instructions](README.md#reproduce-ci). The Chromium suite checks Baseline's opening and first close, expanded growth and contributions, autosave and reload, independent FI settings and readiness after duplication, invalid loan duration and recovery, and mobile panel and table behavior.

The restart test saves two plans, changes the theme and launches a new server process with the same SQLite file. It verifies the selected plan, theme, balances and projection after startup.

Run `make browser-smoke` independently for Firefox and WebKit. On a fresh Ubuntu runner add `PLAYWRIGHT_FLAGS=--with-deps`. Each pull request, merge group and push to `main` runs this job alongside the full Chromium suite. The smoke configuration selects three existing `@smoke` tests for plan entry and autosave, the native duplicate dialog, keyboard year selection and restoration after reload. Each test starts a built local server with its own disposable SQLite database and needs no sign-in credentials.

Still check the chart views, hover details and dollar modes by hand. Also verify future property activation, joint and gross income, state taxes and loan details, stale tabs, and the remaining plan management dialogs. Use the steps below for the full walkthrough.

## Full walkthrough

Use a disposable database with fictional data. On Windows run `./finplan.exe --server-port 18763 --database-path dist/demo.db` and open [the test server](http://127.0.0.1:18763/). Use a new file name for each clean run.

1. The new plan is Baseline, with zero financial amounts. Set take-home income to $90,000, spending to $62,000, FI spending to $60,000 and retirement spending to $53,000. Use $64,500 in equities returning 5.8%. Keep the other defaults. Wait for **Saved**.
2. Verify the opening balance is $64,500 and the first annual close is $96,241. Expand the first year and verify $3,741 growth and $28,000 contributions. Review all three chart views, hover points and select today's dollars.
3. Duplicate as Later FI. Disable the FI phase on the copy. Its chart should have two phases and still report readiness at 60. Switch back to Baseline and verify the FI phase is enabled and readiness is unreached. Select the copy again.
4. Stop and relaunch the executable using the same database, then reload the browser. The copy and its FI setting should be restored. Switch between dark and light themes and reload.
5. Add a $50,000 future property at 0% return starting two years from now. Verify the start age changes and opening equity is unchanged. Check the expanded annual records immediately before and after activation.
6. Test joint planning, gross income, state selection and a scheduled loan. Check the tax and debt details. Try an invalid term and verify that the app shows an error and blocks switching until corrected.
7. Open another tab on the same plan. Edit and save in one, then change a value in the stale tab. Verify a conflict is visible and the first save survives a reload. Discard only disposable test edits.
8. Verify that the mobile layout shows a collapsible input panel and that tables can scroll horizontally. Check creation, renaming and the confirmation dialog using a disposable plan.

## Hosted key checks

Run `npm test -- auth.spec.mjs contract.spec.mjs` in `browser` after browser setup. The disposable HTTPS fixture can advance its key clock through test-only standard input. Verify the 30-day default, a 15-minute trial, one-time disclosure, full public ID, recorded denial, expiry without a revoke button and Activity at phone width. Confirm that refresh and pagination never restore the secret and another account cannot see the previous list. Repeat with a replacement using the same name and compare the IDs.

## Connected apps

Run `npm test -- connected-apps.spec.mjs contract.spec.mjs` in `browser`. The HTTPS fixture starts with one synthetic MCP connection and one recorded call. The consent test signs in through a local provider, checks the 30-day default, then tests canceling and approving access with a separate loopback HTTPS callback.

At phone width, open **… → Connected apps** and check the app ID, permissions, approval time, expiration and last use. Open **Activity** and match the connection ID and UTC time. Disconnect the app, then verify the old activity remains visible only to its owner. The contract test validates the management responses against OpenAPI. The browser checks run without a live MCP client or any external account.

## Revision recovery

1. In a disposable plan, edit income and immediately open **Plan actions → Revision history**. Check that the saved change appears once and that invalid edits remain visible when saving fails.
   Try **Use estimate** on a pension while delaying the benefit response. Open history while the request is pending. The estimate should save once before the list appears and remain recoverable after a restore.
2. Add a cash asset through the [example client](scripts/add-asset.mjs). Check the key ID, UTC timestamp and asset amount in the preview. Test duplicate names and names containing HTML as plain text.
3. Open a second tab. Confirm a restore in the first tab, then edit the second. Verify the stale save fails and the first tab still shows the restored inputs after reload.
4. Make enough edits to page through the latest 32 versions. Duplicate the plan and check its separate history. Confirm the deletion warning mentions history before removing the disposable original.
