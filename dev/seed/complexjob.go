package main

// complexParallelJobs returns long, multistage, parallel-heavy fixture jobs
// designed to exercise the Stage Timeline View (scrolling, multiple parallel
// waves, staggered branch durations, per-stage log de-interleaving, approval
// pauses, unstable stages, and mid/late parallel failures).
func complexParallelJobs() []jobDef {
	return []jobDef{
		{
			name:    "complex-parallel-pipeline",
			parents: nil,
			desc:    "Long multistage release matrix with 5 parallel waves (25 parallel branches, 29 navigable stages) for testing the Stage Timeline View",
			config: multiParamPipelineXML(
				"Long multistage release matrix with 5 parallel waves (25 parallel branches, 29 navigable stages)",
				[]paramDef{
					choiceParam("SCENARIO", []string{"success", "fail-parallel", "unstable", "fail-late"}, "Execution outcome to simulate"),
					choiceParam("SPEED", []string{"fast", "normal", "long"}, "Duration multiplier: fast (~40s), normal (~2m), long (~5m)"),
					boolParam("REQUIRE_APPROVAL", false, "Pause at Release Gate waiting for manual input approval"),
					stringParam("BUILD_NAME", "", "Optional custom build displayName (defaults to an intentionally long release name)"),
				},
				complexParallelPipelineScript(),
			),
			builds: []map[string]string{
				{"SCENARIO": "fail-late", "SPEED": "fast", "REQUIRE_APPROVAL": "false"},
				{"SCENARIO": "fail-parallel", "SPEED": "fast", "REQUIRE_APPROVAL": "false"},
				{"SCENARIO": "unstable", "SPEED": "fast", "REQUIRE_APPROVAL": "false"},
				{"SCENARIO": "success", "SPEED": "fast", "REQUIRE_APPROVAL": "false"},
			},
		},
	}
}

func complexParallelPipelineScript() string {
	return `
def speedMult() {
    if (params.SPEED == 'long') {
        return 8
    }
    if (params.SPEED == 'normal') {
        return 3
    }
    return 1
}

def scaled(int baseSecs) {
    return baseSecs * speedMult()
}

pipeline {
    agent any
    stages {
        stage('Checkout & Workspace') {
            steps {
                script {
                    def customName = (params.BUILD_NAME ?: '').trim()
                    if (customName) {
                        currentBuild.displayName = customName
                    } else {
                        currentBuild.displayName = "#${env.BUILD_NUMBER} release/v2.14.0-rc.3-${params.SCENARIO}-${params.SPEED}-eu-us-ap-multi-region-canary-verification-9f3a2c1"
                    }
                }
                withEnv(["JENKTUI_BUILD_NAME=${currentBuild.displayName}"]) {
                    sh label: 'Clone repository & resolve metadata', script: """
                        echo "[checkout] build_name=\$JENKTUI_BUILD_NAME"
                        echo "[checkout] branch=main commit=9f3a2c1 scenario=${params.SCENARIO} speed=${params.SPEED}"
                        echo "[checkout] require_approval=${params.REQUIRE_APPROVAL} mult=${speedMult()}x"
                        sleep ${scaled(1)}
                        echo "[checkout] workspace prepared"
                    """
                }
            }
        }

        stage('Static Analysis & Pre-flight') {
            parallel {
                stage('Go Lint & Vet') {
                    steps {
                        sh label: 'Run golangci-lint', script: """
                            echo "[go-lint] analyzing 84 packages..."
                            sleep ${scaled(2)}
                            echo "[go-lint] 0 issues found"
                        """
                        sh label: 'Run go vet', script: """
                            echo "[go-vet] checking printf formats and lock copies..."
                            sleep ${scaled(1)}
                            echo "[go-vet] passed"
                        """
                    }
                }
                stage('TypeScript & ESLint') {
                    steps {
                        sh label: 'Type-check frontend', script: """
                            echo "[ts-eslint] running tsc --noEmit on 312 files..."
                            sleep ${scaled(2)}
                            echo "[ts-eslint] typecheck clean"
                        """
                        sh label: 'Run ESLint rules', script: """
                            echo "[ts-eslint] linting components and hooks..."
                            sleep ${scaled(3)}
                            echo "[ts-eslint] 0 errors, 2 warnings"
                        """
                    }
                }
                stage('Secret & License Scan') {
                    steps {
                        sh label: 'Scan secrets with gitleaks', script: """
                            echo "[sec-scan] scanning commit history for credentials..."
                            sleep ${scaled(2)}
                            echo "[sec-scan] no leaked secrets detected"
                        """
                        sh label: 'Verify dependency licenses', script: """
                            echo "[sec-scan] auditing 198 direct and transitive modules..."
                            sleep ${scaled(2)}
                            echo "[sec-scan] all licenses compliant (MIT/Apache-2.0/BSD)"
                        """
                    }
                }
                stage('Terraform Validate') {
                    steps {
                        sh label: 'Check Terraform formatting', script: """
                            echo "[tf-validate] running terraform fmt -check -recursive..."
                            sleep ${scaled(1)}
                        """
                        sh label: 'Validate infrastructure modules', script: """
                            echo "[tf-validate] validating 6 environment stacks..."
                            sleep ${scaled(1)}
                            echo "[tf-validate] configuration valid"
                        """
                    }
                }
            }
        }

        stage('Build Artifacts Matrix') {
            parallel {
                stage('API Server (linux/amd64)') {
                    steps {
                        sh label: 'Compile amd64 binary', script: """
                            echo "[api-amd64] GOOS=linux GOARCH=amd64 go build ./cmd/api"
                            sleep ${scaled(3)}
                            echo "[api-amd64] binary size: 28.4 MiB"
                        """
                        sh label: 'Run binary self-check', script: """
                            echo "[api-amd64] verifying embedded migrations and version flags..."
                            sleep ${scaled(2)}
                            echo "[api-amd64] self-check OK"
                        """
                    }
                }
                stage('API Server (linux/arm64)') {
                    steps {
                        sh label: 'Cross-compile arm64 binary', script: """
                            echo "[api-arm64] GOOS=linux GOARCH=arm64 go build ./cmd/api"
                            sleep ${scaled(4)}
                            echo "[api-arm64] binary size: 27.1 MiB"
                        """
                        sh label: 'Verify ELF header & symbols', script: """
                            echo "[api-arm64] checking AArch64 static linking..."
                            sleep ${scaled(3)}
                            echo "[api-arm64] ELF verification OK"
                        """
                    }
                }
                stage('Worker Service') {
                    steps {
                        sh label: 'Build background worker', script: """
                            echo "[worker] compiling queue processor and scheduler..."
                            sleep ${scaled(2)}
                        """
                        sh label: 'Bundle SQL migrations', script: """
                            echo "[worker] packaging 42 schema migrations..."
                            sleep ${scaled(2)}
                            echo "[worker] artifact ready"
                        """
                    }
                }
                stage('Web Frontend Bundle') {
                    steps {
                        sh label: 'Install frontend packages', script: """
                            echo "[web-bundle] restoring pnpm lockfile cache..."
                            sleep ${scaled(3)}
                        """
                        sh label: 'Build production assets', script: """
                            echo "[web-bundle] running vite build (chunking + sourcemaps)..."
                            sleep ${scaled(3)}
                            echo "[web-bundle] dist/ ready (1.42 MiB gzipped)"
                        """
                    }
                }
                stage('CLI Binaries') {
                    steps {
                        sh label: 'Cross-compile CLI targets', script: """
                            echo "[cli-build] building linux, darwin, and windows binaries..."
                            sleep ${scaled(2)}
                        """
                        sh label: 'Generate SHA-256 checksums', script: """
                            echo "[cli-build] writing checksums.txt..."
                            sleep ${scaled(1)}
                            echo "[cli-build] 6 archives signed"
                        """
                    }
                }
                stage('Container Images') {
                    steps {
                        sh label: 'Build multi-arch OCI layers', script: """
                            echo "[oci-build] building distroless images for api, worker, web..."
                            sleep ${scaled(4)}
                            echo "[oci-build] manifest digest sha256:4a91f0c8e21b"
                        """
                        sh label: 'Scan container CVEs', script: """
                            echo "[oci-build] running trivy image scan (CRITICAL,HIGH)..."
                            sleep ${scaled(4)}
                            echo "[oci-build] 0 critical, 0 high vulnerabilities"
                        """
                    }
                }
            }
        }

        stage('Package & Publish Registry') {
            steps {
                sh label: 'Push signed OCI images & manifests', script: """
                    echo "[publish] pushing multi-arch manifest list to registry.internal/platform:build-${BUILD_NUMBER}"
                    sleep ${scaled(2)}
                    echo "[publish] cosign signature attached"
                """
            }
        }

        stage('Test & Verification Matrix') {
            parallel {
                stage('Unit: Core Engine') {
                    steps {
                        sh label: 'Run core unit tests', script: """
                            echo "[unit-core] running 418 tests across 24 packages..."
                            sleep ${scaled(2)}
                        """
                        sh label: 'Enforce coverage threshold', script: """
                            echo "[unit-core] coverage=89.4% (min 80.0%)"
                            sleep ${scaled(2)}
                            echo "[unit-core] passed"
                        """
                    }
                }
                stage('Unit: Auth & Billing') {
                    steps {
                        sh label: 'Run OAuth & RBAC tests', script: """
                            echo "[unit-auth] verifying token rotation and policy evaluation..."
                            sleep ${scaled(3)}
                        """
                        sh label: 'Run billing ledger tests', script: """
                            echo "[unit-auth] verifying idempotent invoice calculations..."
                            sleep ${scaled(2)}
                            echo "[unit-auth] 214 tests passed"
                        """
                    }
                }
                stage('Integration: Postgres') {
                    steps {
                        sh label: 'Apply schema migrations', script: """
                            echo "[int-pg] booting ephemeral postgres:16 instance..."
                            sleep ${scaled(3)}
                            echo "[int-pg] applied 42 migrations cleanly"
                        """
                        script {
                            if (params.SCENARIO == 'fail-parallel') {
                                sh label: 'Execute SQL integration suite', script: """
                                    echo "[int-pg] running transactional isolation tests..."
                                    sleep ${scaled(4)}
                                    echo "[int-pg] FAIL TestLedgerSerializableRetry: deadlock detected on partition 4"
                                    echo "[int-pg] FAIL TestOutboxClaimConcurrency: expected 1 winner, got 2"
                                    exit 1
                                """
                            } else {
                                sh label: 'Execute SQL integration suite', script: """
                                    echo "[int-pg] running transactional isolation tests..."
                                    sleep ${scaled(4)}
                                    echo "[int-pg] all 96 integration tests passed"
                                """
                            }
                        }
                    }
                }
                stage('Integration: Redis & Queue') {
                    steps {
                        sh label: 'Start worker consumers', script: """
                            echo "[int-redis] connecting 4 worker consumers to stream..."
                            sleep ${scaled(3)}
                        """
                        sh label: 'Verify pub/sub & retry DLQ', script: """
                            echo "[int-redis] processed 1,000 events with 0 lost messages"
                            sleep ${scaled(3)}
                            echo "[int-redis] passed"
                        """
                    }
                }
                stage('Contract & Schema Tests') {
                    steps {
                        sh label: 'Validate OpenAPI v3 contracts', script: """
                            echo "[contract] diffing openapi.yaml against live handlers..."
                            sleep ${scaled(2)}
                        """
                        sh label: 'Check Protobuf wire compatibility', script: """
                            echo "[contract] buf breaking --against main: clean"
                            sleep ${scaled(1)}
                            echo "[contract] passed"
                        """
                    }
                }
                stage('E2E: Checkout Flow') {
                    steps {
                        sh label: 'Seed browser fixtures', script: """
                            echo "[e2e-checkout] provisioning ephemeral staging tenant..."
                            sleep ${scaled(4)}
                        """
                        script {
                            if (params.SCENARIO == 'unstable') {
                                catchError(buildResult: 'UNSTABLE', stageResult: 'UNSTABLE') {
                                    sh label: 'Run Playwright checkout specs', script: """
                                        echo "[e2e-checkout] executing 38 Playwright browser journeys..."
                                        sleep ${scaled(5)}
                                        echo "[e2e-checkout] WARN: 2 specs flaked on retry #2 (marking UNSTABLE)"
                                        exit 1
                                    """
                                }
                            } else {
                                sh label: 'Run Playwright checkout specs', script: """
                                    echo "[e2e-checkout] executing 38 Playwright browser journeys..."
                                    sleep ${scaled(5)}
                                    echo "[e2e-checkout] 38/38 specs passed"
                                """
                            }
                        }
                    }
                }
                stage('Security: DAST & SBOM') {
                    steps {
                        sh label: 'Generate CycloneDX SBOM', script: """
                            echo "[sec-dast] writing sbom.cdx.json (412 components)..."
                            sleep ${scaled(3)}
                        """
                        sh label: 'Run OWASP baseline scan', script: """
                            echo "[sec-dast] scanning staging endpoints for OWASP Top 10..."
                            sleep ${scaled(4)}
                            echo "[sec-dast] 0 high-risk alerts"
                        """
                    }
                }
            }
        }

        stage('Release Gate') {
            steps {
                sh label: 'Evaluate release policy & freeze window', script: """
                    echo "[release-gate] verifying change freeze calendar and SLO budget..."
                    sleep ${scaled(1)}
                    echo "[release-gate] automated policy checks passed"
                """
                script {
                    if (params.REQUIRE_APPROVAL) {
                        input message: 'Approve production rollout across 5 regions?', ok: 'Approve Rollout'
                        echo '[release-gate] manual production approval granted'
                    }
                }
            }
        }

        stage('Canary & Regional Rollout') {
            parallel {
                stage('Rollout: us-east-1') {
                    steps {
                        sh label: 'Deploy 10% canary (us-east-1)', script: """
                            echo "[us-east-1] shifting 10% traffic to build-${BUILD_NUMBER}..."
                            sleep ${scaled(2)}
                        """
                        sh label: 'Promote 100% traffic (us-east-1)', script: """
                            echo "[us-east-1] canary healthy; promoting 100% traffic..."
                            sleep ${scaled(2)}
                            echo "[us-east-1] rollout complete"
                        """
                    }
                }
                stage('Rollout: us-west-2') {
                    steps {
                        sh label: 'Deploy 10% canary (us-west-2)', script: """
                            echo "[us-west-2] shifting 10% traffic to build-${BUILD_NUMBER}..."
                            sleep ${scaled(3)}
                        """
                        sh label: 'Promote 100% traffic (us-west-2)', script: """
                            echo "[us-west-2] canary healthy; promoting 100% traffic..."
                            sleep ${scaled(2)}
                            echo "[us-west-2] rollout complete"
                        """
                    }
                }
                stage('Rollout: eu-west-1') {
                    steps {
                        sh label: 'Deploy 10% canary (eu-west-1)', script: """
                            echo "[eu-west-1] shifting 10% traffic to build-${BUILD_NUMBER}..."
                            sleep ${scaled(3)}
                        """
                        script {
                            if (params.SCENARIO == 'fail-late') {
                                sh label: 'Promote 100% traffic (eu-west-1)', script: """
                                    echo "[eu-west-1] monitoring canary p99 latency and 5xx rate..."
                                    sleep ${scaled(3)}
                                    echo "[eu-west-1] ERROR: 5xx rate spiked to 4.8% (threshold 0.5%)"
                                    echo "[eu-west-1] aborting promotion and triggering automatic rollback"
                                    exit 1
                                """
                            } else {
                                sh label: 'Promote 100% traffic (eu-west-1)', script: """
                                    echo "[eu-west-1] canary healthy; promoting 100% traffic..."
                                    sleep ${scaled(3)}
                                    echo "[eu-west-1] rollout complete"
                                """
                            }
                        }
                    }
                }
                stage('Rollout: eu-central-1') {
                    steps {
                        sh label: 'Deploy 10% canary (eu-central-1)', script: """
                            echo "[eu-central-1] shifting 10% traffic to build-${BUILD_NUMBER}..."
                            sleep ${scaled(2)}
                        """
                        sh label: 'Promote 100% traffic (eu-central-1)', script: """
                            echo "[eu-central-1] canary healthy; promoting 100% traffic..."
                            sleep ${scaled(3)}
                            echo "[eu-central-1] rollout complete"
                        """
                    }
                }
                stage('Rollout: ap-southeast-1') {
                    steps {
                        sh label: 'Deploy 10% canary (ap-southeast-1)', script: """
                            echo "[ap-southeast-1] shifting 10% traffic to build-${BUILD_NUMBER}..."
                            sleep ${scaled(4)}
                        """
                        sh label: 'Promote 100% traffic (ap-southeast-1)', script: """
                            echo "[ap-southeast-1] canary healthy; promoting 100% traffic..."
                            sleep ${scaled(4)}
                            echo "[ap-southeast-1] rollout complete"
                        """
                    }
                }
            }
        }

        stage('Post-Deploy Verification') {
            parallel {
                stage('Synthetic Health Checks') {
                    steps {
                        sh label: 'Probe global endpoints', script: """
                            echo "[post-health] probing 5 regional edge VIPs..."
                            sleep ${scaled(2)}
                        """
                        sh label: 'Verify TLS & DNS', script: """
                            echo "[post-health] TLS 1.3 and GeoDNS routing verified"
                            sleep ${scaled(1)}
                        """
                    }
                }
                stage('Latency & Error Budget') {
                    steps {
                        sh label: 'Query p99 SLO metrics', script: """
                            echo "[post-slo] global p99=41ms (budget 120ms)"
                            sleep ${scaled(2)}
                        """
                        sh label: 'Verify error rate < 0.1%', script: """
                            echo "[post-slo] 5xx rate=0.01% across all regions"
                            sleep ${scaled(3)}
                        """
                    }
                }
                stage('Smoke Test Suite') {
                    steps {
                        sh label: 'Run critical user journeys', script: """
                            echo "[post-smoke] auth, search, and checkout green in all regions"
                            sleep ${scaled(2)}
                        """
                        sh label: 'Validate audit trail', script: """
                            echo "[post-smoke] deployment audit records persisted"
                            sleep ${scaled(2)}
                        """
                    }
                }
            }
        }

        stage('Finalize & Notify') {
            steps {
                sh label: 'Generate release summary report', script: """
                    cat > release-report.json <<EOF
{"build": ${BUILD_NUMBER}, "scenario": "${params.SCENARIO}", "speed": "${params.SPEED}", "regions": 5, "parallel_waves": 5, "status": "completed"}
EOF
                    echo "[finalize] release summary generated"
                    sleep ${scaled(1)}
                """
                archiveArtifacts artifacts: 'release-report.json', fingerprint: true
            }
        }
    }
}
`
}
