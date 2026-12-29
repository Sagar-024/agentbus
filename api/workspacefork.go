package api

// forkNotApplied: an apply or an update of a workspace made from another's
// copy. Its copy started from that copy's checkpoint, not from the folders,
// so its changes have no base in them to apply against or merge with.
const forkNotApplied = "this workspace is made from another workspace's copy: its changes stay in the record and are not applied to the folders, and the folders are not merged into it"
