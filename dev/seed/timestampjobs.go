package main

import "fmt"

// freestyleTimestamperXML builds a Freestyle job with the Timestamper plugin's
// TimestamperBuildWrapper enabled. Unlike Pipeline `timestamps()`, Freestyle
// stores timestamps out-of-band as TimestampNote console notes: `/consoleText`
// stays plain while `/logText/progressiveHtml` and `/timestamps` render them.
func freestyleTimestamperXML(desc, shell string) string {
	return fmt.Sprintf(`<?xml version='1.0' encoding='UTF-8'?>
<project>
  <description>%s</description>
  <builders>
    <hudson.tasks.Shell>
      <command>%s</command>
    </hudson.tasks.Shell>
  </builders>
  <buildWrappers>
    <hudson.plugins.timestamper.TimestamperBuildWrapper plugin="timestamper"/>
  </buildWrappers>
</project>`, xmlEscape(desc), xmlEscape(shell))
}

// timestampJobs returns fixture jobs that exercise Jenkins Timestamper plugin
// output (both Pipeline and Freestyle) alongside real-world tool/application
// timestamp formats commonly seen in production Jenkins logs.
func timestampJobs() []jobDef {
	parents := []string{"DevTeam", "Backend"}

	return []jobDef{
		{
			name:    "timestamper-pipeline",
			parents: parents,
			desc:    "Pipeline using Jenkins Timestamper (options { timestamps() }) with ANSI colors and parallel stages",
			config:  pipelineXML("Pipeline using Jenkins Timestamper (options { timestamps() }) with ANSI colors and parallel stages", timestamperPipelineScript()),
			builds:  []map[string]string{nil},
		},
		{
			name:    "timestamper-freestyle",
			parents: parents,
			desc:    "Freestyle job with TimestamperBuildWrapper (TimestampNote console notes)",
			config: freestyleTimestamperXML(
				"Freestyle job with TimestamperBuildWrapper (TimestampNote console notes)",
				`echo "Starting freestyle build with TimestamperBuildWrapper..."
sleep 1
echo "[INFO] Fetching dependencies..."
sleep 2
echo "[WARN] Cache miss for module-core, rebuilding from source"
sleep 1
echo "[INFO] Build finished successfully"`,
			),
			builds: []map[string]string{nil},
		},
		{
			name:    "timestamp-formats-log",
			parents: parents,
			desc:    "Emits real-world CI/tool log timestamp formats (ISO-8601, RFC3339, Log4j, Go, Syslog, elapsed, JSON, and double-timestamped)",
			config:  pipelineXML("Emits real-world CI/tool log timestamp formats (ISO-8601, RFC3339, Log4j, Go, Syslog, elapsed, JSON, and double-timestamped)", timestampFormatsScript()),
			builds:  []map[string]string{nil},
		},
	}
}

func timestamperPipelineScript() string {
	return `
pipeline {
    agent any
    options {
        timestamps()
        ansiColor('xterm')
    }
    stages {
        stage('Prepare') {
            steps {
                sh label: 'Print environment metadata', script: '''
                    printf '\033[1m=== Timestamper Pipeline Build ===\033[0m\n'
                    echo "Build #${BUILD_NUMBER} starting on $(hostname)"
                    sleep 1
                    echo "Workspace ready"
                '''
            }
        }
        stage('Parallel Checks') {
            parallel {
                stage('Lint') {
                    steps {
                        sh label: 'Run linter', script: '''
                            printf '\033[32mINFO\033[0m linting 42 files...\n'
                            sleep 2
                            printf '\033[32mINFO\033[0m lint clean\n'
                        '''
                    }
                }
                stage('Unit Tests') {
                    steps {
                        sh label: 'Run unit tests', script: '''
                            printf '\033[36mDEBUG\033[0m running test suite...\n'
                            sleep 1
                            printf '\033[33mWARN\033[0m TestRetryBackoff took 850ms\n'
                            sleep 2
                            printf '\033[32mINFO\033[0m 128/128 tests passed\n'
                        '''
                    }
                }
            }
        }
        stage('Package') {
            steps {
                sh label: 'Package artifact', script: '''
                    echo "Creating release archive..."
                    sleep 1
                    echo "Artifact packaged cleanly"
                '''
            }
        }
    }
}`
}

func timestampFormatsScript() string {
	return `
pipeline {
    agent any
    stages {
        stage('ISO-8601 & RFC 3339') {
            steps {
                sh label: 'Docker, Kubernetes, systemd, and UTC/offset ISO timestamps', script: '''
                    cat <<'EOF'
2026-12-05T09:13:47Z INFO  [ci-runner] Starting build job #412
2026-12-05T09:13:47.123Z INFO  [api] Listening on :8080
2026-12-05T09:13:47.123456789Z stdout F [k8s/pod-api-7f9b] healthcheck OK
2026-12-05T10:13:48.450+01:00 WARN  [worker] queue depth=84 (threshold=50)
2026-12-05T04:13:49-05:00 ERROR [db] connection pool exhausted, retrying
[2026-12-05T09:13:50.008Z] [Pipeline] sh (bracketed ISO-8601 UTC like Jenkins Timestamper)
EOF
                '''
            }
        }
        stage('Java, Python & Go Logs') {
            steps {
                sh label: 'Space-separated date+time and slash-date log formats', script: '''
                    cat <<'EOF'
2026-12-05 09:13:47,123 INFO  [main] com.example.App - Starting Application v2.14.0 (Log4j/Python comma-ms)
2026-12-05 09:13:47.456  INFO 18422 --- [           main] o.s.b.w.embedded.tomcat.TomcatWebServer  : Tomcat started on port 8080
2026-12-05 09:13:48.012 UTC [pg-migrate] applied migration 20261205_add_idx.sql
2026/12/05 09:13:48 http: starting TLS listener on 0.0.0.0:8443
2026/12/05 09:13:49.204115 server.go:92: accepted connection from 10.0.4.12
EOF
                '''
            }
        }
        stage('Short, Bracketed & Elapsed') {
            steps {
                sh label: 'Time-only, 12-hour, and relative/elapsed build tool formats', script: '''
                    cat <<'EOF'
09:13:47  Building project api-service...
[09:13:47] Starting 'compile-assets'...
09:13:47.123 [INFO] --- maven-surefire-plugin:3.2.5:test (default-test) @ core ---
09:13:48 AM [INFO] 142 tests completed, 0 failed
00:00:01.234  Elapsed step: restore cache
[+00:01:23]   Elapsed step: integration tests finished
#12 [builder 4/6] RUN go test ./...
#12 4.32s DONE
EOF
                '''
            }
        }
        stage('Syslog, CLF & Structured JSON') {
            steps {
                sh label: 'Syslog RFC 3164, HTTP access CLF, and JSON log lines', script: '''
                    cat <<'EOF'
Dec  5 09:13:47 ci-agent-04 systemd[1]: Started docker.service.
10.0.2.15 - admin [05/Dec/2026:09:13:47 +0000] "POST /job/api-service/build HTTP/1.1" 201 0
{"time":"2026-12-05T09:13:47.123Z","level":"info","service":"billing","msg":"invoice settled","duration_ms":42}
{"ts":1796462027.456,"level":"warn","caller":"retry.go:41","msg":"upstream 503, backing off"}
EOF
                '''
            }
        }
        stage('Double-Timestamped (Timestamper + Tool)') {
            steps {
                timestamps {
                    sh label: 'Jenkins timestamps() wrapping tool-timestamped output', script: '''
                        echo "2026-12-05T09:13:47.123Z INFO  [k8s] rollout status: 3/3 replicas ready"
                        sleep 1
                        echo "2026-12-05 09:13:48,456 WARN  [pytest] 1 test skipped (slow)"
                        sleep 1
                        echo "[09:13:49] Done in 1.84s."
                    '''
                }
            }
        }
    }
}`
}
