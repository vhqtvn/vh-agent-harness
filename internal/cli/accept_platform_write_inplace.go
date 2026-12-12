package cli

// The CLI-private writeAcceptLiveInPlace and portable writeAcceptLiveByRename
// implementations have been retired and converged onto
// internal/safewrite.Overwrite (which enforces O_NOFOLLOW|O_NONBLOCK + Fstat
// validation on supported Unix targets and fails closed on unlisted platforms).
// No second no-follow writer remains in package cli.
