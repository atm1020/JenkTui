package main

// logStyleJobs returns fixture jobs that exercise log viewer styling,
// soft-wrapping, continuation gutters, embedded ANSI colors, timestamps,
// visual selection, and search highlights across wrapped continuation rows.
func logStyleJobs() []jobDef {
	parents := []string{"DevTeam", "Backend"}

	return []jobDef{
		{
			name:    "log-wrap-styles",
			parents: parents,
			desc:    "Exercises log viewer wrap rendering, continuation gutters, styled levels, ANSI colors, timestamps, and search matches on wrapped rows",
			config:  pipelineXML("Exercises log viewer wrap rendering, continuation gutters, styled levels, ANSI colors, timestamps, and search matches on wrapped rows", logWrapStylesScript()),
			builds:  []map[string]string{nil},
		},
	}
}

func logWrapStylesScript() string {
	return `
pipeline {
    agent any
    options {
        ansiColor('xterm')
    }
    stages {
        stage('Long Wrapped Stacktraces') {
            steps {
                sh label: 'Emit long stacktrace lines mixed with short lines', script: '''
                    cat <<'EOF'
Started log-wrap-styles verification run
org.codehaus.groovy.control.MultipleCompilationErrorsException: startup failed: WorkflowScript: 17: unexpected token while evaluating deeply nested pipeline closure in sandboxed execution context
    at org.codehaus.groovy.control.ErrorCollector.failIfErrors(ErrorCollector.java:309)
    at PluginClassLoader for script-security//org.jenkinsci.plugins.scriptsecurity.sandbox.groovy.GroovySandbox$Scope.parse(GroovySandbox.java:162) -- extra context explaining how a very long Java stack frame wraps cleanly across two or three terminal rows in both split and zoomed views
    at PluginClassLoader for workflow-cps//org.jenkinsci.plugins.workflow.cps.CpsGroovyShell.doParse(CpsGroovyShell.java:190) -- second long frame with trailing detail: module=workflow-cps, revision=3961.ve48ee2c44a_b_3, classLoader=PluginClassLoader
    at PluginClassLoader for workflow-cps//org.jenkinsci.plugins.workflow.cps.CpsFlowExecution.parseScript(CpsFlowExecution.java:652) -- third long frame verifying continuation gutter alignment and full-width row highlight
    at hudson.model.ResourceController.execute(ResourceController.java:97)
Short line between stacktraces
    at hudson.model.Executor.run(Executor.java:456)
EOF
                '''
            }
        }
        stage('Styled Levels & Timestamps') {
            steps {
                sh label: 'Emit long timestamped ERROR/WARN/INFO/SUCCESS lines', script: '''
                    cat <<'EOF'
2026-12-06T09:30:01.104Z INFO  [deploy-controller] Starting rollout for service=checkout-api namespace=prod-eu-west-1 image=registry.internal.example.com/platform/checkout-api:2026.12.06-rc4-abcdef1234567890 replicas=12 strategy=RollingUpdate maxUnavailable=1 maxSurge=2
2026-12-06T09:30:02.418Z WARN  [deploy-controller] Readiness probe slow on pod=checkout-api-7f9b8c6d5-x9k2p endpoint=http://10.42.18.91:8080/healthz/ready latency_ms=1840 threshold_ms=1000 -- retrying before marking degraded
2026-12-06T09:30:03.902Z ERROR [deploy-controller] Upstream TLS handshake failed for cluster=payments-primary host=payments-grpc.prod-eu-west-1.svc.cluster.local:9443 err="x509: certificate signed by unknown authority" WRAP_MATCH_TOKEN retry=3/3
2026-12-06T09:30:04.220Z DEBUG [deploy-controller] Dumping effective config map checksum=sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08 keys=[DATABASE_URL,REDIS_ADDR,OTEL_EXPORTER_OTLP_ENDPOINT,FEATURE_FLAGS_JSON]
2026-12-06T09:30:05.005Z INFO  [deploy-controller] Fallback bundle loaded; health checks returned SUCCESS across all 12/12 replicas in 4.12s
EOF
                '''
            }
        }
        stage('ANSI Colors & Search Targets') {
            steps {
                sh label: 'Emit embedded ANSI styles and search tokens on continuation rows', script: '''
                    printf '\033[1;36m[ANSI]\033[0m First segment has \033[32mgreen status text\033[0m followed by a long description that pushes \033[33mWRAP_MATCH_TOKEN\033[0m well onto the second wrapped row and ends with \033[31mred error suffix text\033[0m past column 180\n'
                    printf '\033[35m[TRACE]\033[0m Multi-span ANSI line: \033[1mbold header\033[0m | \033[34mblue-segment-alpha-beta-gamma-delta-epsilon-zeta-eta-theta\033[0m | \033[33myellow-segment-iota-kappa-lambda-mu-nu-xi-omicron-pi\033[0m | WRAP_MATCH_TOKEN | \033[32mgreen-tail-rho-sigma-tau\033[0m\n'
                    printf '\033[31mERROR:\033[0m Failure summary with WRAP_MATCH_TOKEN near the start and another WRAP_MATCH_TOKEN far out past column 160 so searching with /WRAP_MATCH_TOKEN and stepping with n/p exercises both row 0 and continuation rows\n'
                '''
            }
        }
        stage('Boundary & Visual Selection Mix') {
            steps {
                sh label: 'Emit empty, short, 80-col, 120-col, and 260-col lines', script: '''
                    cat <<'EOF'
short-line-01

short-line-02 (preceded by blank line)
width-080: 012345678901234567890123456789012345678901234567890123456789012345678
width-120: 0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345678
width-260: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb cccccccccccccccccccccccccccccccccccccccc dddddddddddddddddddddddddddddddddddddddd eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee ffffffffffffffffffffffffffffffffffffffff tail-end
short-line-03 (after 260-col wrapped line)
EOF
                '''
            }
        }
    }
}`
}
