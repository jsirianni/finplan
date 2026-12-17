# Consume the application's Go coverprofile. A block's second field is its
# statement count and the third is the exact execution count.
NR == 1 || /^finplan\/internal\/pgtest\// { next }
{
    path = $1
    sub(/^finplan\//, "", path)
    pkg = path
    sub(/\/[^/]+$/, "", pkg)
    if (!(pkg in total)) order[++packages] = pkg
    total[pkg] += $2

    required = path ~ /^(cmd\/finplan\/|internal\/config\/|internal\/storage\/(migrate|postgres)\.go:)/
    if (path ~ /^internal\/storage\/migrate\.go:/) migration += $2
    if (required) enforced += $2
    if ($2 == 0 || $3 != 0) next

    if (required) {
        failed += $2
        missed[pkg] += $2
    } else {
        review[pkg] += $2
    }
    # Keep every range in the log and a few examples in the job summary.
    print (required ? "Required" : "Review"), path, $2, "missed" > "/dev/stderr"
    if (++blocks[pkg] <= 5) {
        sub(/^.*\//, "", path)
        sub(/,.*/, "", path)
        locations[pkg] = locations[pkg] (blocks[pkg] > 1 ? ", " : "") "`" path "`"
    }
}
END {
    print "### Go statement coverage"
    print ""
    print "Required gaps fail CI in the CLI, configuration, storage/migrate.go and storage/postgres.go. Other gaps are for review. The job log lists every missed block."
    print ""
    print "| Package | Statements | Required misses | Review misses | First missed locations |"
    print "| --- | ---: | ---: | ---: | --- |"
    for (i = 1; i <= packages; i++) {
        pkg = order[i]
        printf "| `%s` | %d | %d | %d | %s%s |\n", pkg, total[pkg], missed[pkg], review[pkg], locations[pkg], (blocks[pkg] > 5 ? ", ..." : "")
    }
    if (!enforced || !migration) print "\n**Required coverage records are missing.**"
    exit (!enforced || !migration || failed > 0)
}
