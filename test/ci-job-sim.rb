# test/ci-job-sim.rb: run the steps of a generated GitHub Actions job, in order, in a running
# container that stands in for the runner (test/e2e-ci.sh, section 11b). It evaluates the `if:`
# conditions and the ${{ }} expressions the generated workflows use, stands in for `uses:` steps
# (checkout = git clone of /e/app.git, setup-node = node --version) and runs every `run:` step with
# bash -eo pipefail. Secrets are read from files in the container (/e/secrets/NAME), never put on a
# command line. Prints "== step <name>: ran|skipped|failed" and the step's output, then "JOB <result>".
# usage: ruby -I -- ci-job-sim.rb WORKFLOW.yml JOB SCENARIO.json CONTAINER
require "yaml"
require "json"
require "shellwords"
require "open3"

wf, job, scen, cont = ARGV
w = YAML.load_file(wf)
j = w["jobs"][job]
sc = JSON.parse(File.read(scen))
ctx = Hash.new("")
ctx["github.event.action"] = sc["action"]
ctx["github.event.pull_request.number"] = sc["number"].to_s
ctx["github.event.pull_request.head.sha"] = sc["sha"]
ctx["github.event.pull_request.head.ref"] = sc["ref"]
ctx["github.event.pull_request.head.repo.full_name"] = sc["head_repo"]
ctx["github.repository"] = sc["repo"]
ctx["github.token"] = "fake-token-not-a-secret"
(sc["secrets"] || []).each { |n| ctx["secrets.#{n}"] = "set" }

def ex(expr, ctx)
  r = expr.gsub(/\b(?:secrets|github|steps)\.[A-Za-z0-9_.-]+/) { %(ctx["#{$&}"]) }
  r = r.gsub("!cancelled()", "true").gsub("always()", "true")
  eval(r, binding) # rubocop:disable Security/Eval (the workflow under test, written by tando)
end

def interp(str, ctx)
  str.to_s.gsub(/\$\{\{(.*?)\}\}/m) { ex($1, ctx).to_s }
end

def dx(cont, cmd)
  o, st = Open3.capture2e("docker", "exec", cont, "bash", "-c", cmd)
  [o, st.success?]
end

# a fresh runner per job, HOME included (an ssh master of the last job must not carry this one)
dx(cont, "rm -rf /tmp/rt /tmp/ws /tmp/gh_path /tmp/h; mkdir -p /tmp/rt /tmp/h /tmp/ws")
failed = false
outcomes = {}
n = 0
j["steps"].each do |s|
  n += 1
  name = s["name"] || "step #{n}"
  cond = s["if"]
  if cond.nil?
    run = !failed
  else
    c = cond.to_s.sub(/\A\$\{\{\s*(.*?)\s*\}\}\z/m, '\1')
    status_fn = c =~ /always\(\)|cancelled\(\)|failure\(\)/
    run = ex(c, ctx) && (status_fn || !failed)
  end
  if !run
    puts "== step #{name}: skipped"
    outcomes[s["id"]] = "skipped" if s["id"]
    ctx["steps.#{s["id"]}.outcome"] = "skipped" if s["id"]
    next
  end
  out = ""
  ok = true
  if s["uses"].to_s.start_with?("actions/checkout@")
    ref = interp(s.dig("with", "ref"), ctx)
    out, ok = dx(cont, "rmdir /tmp/ws; git clone -q /e/app.git /tmp/ws && git -C /tmp/ws checkout -q --detach #{ref.shellescape}")
  elsif s["uses"].to_s.start_with?("actions/setup-node@")
    out, ok = dx(cont, "node --version")
  elsif s["run"]
    wd = s["working-directory"] || j.dig("defaults", "run", "working-directory") || "."
    id = s["id"] || "s#{n}"
    pre = []
    pre << "export HOME=/tmp/h CI=true GITHUB_ACTIONS=true GITHUB_REPOSITORY=#{sc["repo"].shellescape} GITHUB_RUN_ID=42 GITHUB_SERVER_URL=https://github.example"
    pre << "export GITHUB_HEAD_REF=#{sc["ref"].shellescape} GITHUB_REF=refs/pull/#{sc["number"]}/merge RUNNER_TEMP=/tmp/rt GITHUB_PATH=/tmp/gh_path GITHUB_OUTPUT=/tmp/out-#{id}"
    pre << ": > $GITHUB_OUTPUT; touch $GITHUB_PATH"
    pre << 'PATH="/e/pr/bin:$(paste -sd: /tmp/gh_path):$PATH"; PATH=${PATH/::/:}'
    (s["env"] || {}).each do |k, v|
      if v.to_s =~ /\A\$\{\{\s*secrets\.(\w+)\s*\}\}\z/
        pre << (ctx["secrets.#{$1}"] != "" ? "export #{k}=\"$(cat /e/secrets/#{$1})\"" : "export #{k}=")
      else
        pre << "export #{k}=#{interp(v, ctx).shellescape}"
      end
    end
    pre << "cd /tmp/ws/#{wd}"  # a missing directory is a failure, as on a runner
    File.write("#{File.dirname(scen)}/step-#{n}.sh", pre.join("\n") + "\n" + s["run"])
    out, ok = dx(cont, "bash -eo pipefail /e/sim/step-#{n}.sh")
    o2, = dx(cont, "cat /tmp/out-#{id} 2> /dev/null")
    o2.each_line do |l|
      k, v = l.chomp.split("=", 2)
      ctx["steps.#{s["id"]}.outputs.#{k}"] = v.to_s if s["id"] && k
    end
  else
    abort "unsupported step #{name}"
  end
  puts "== step #{name}: #{ok ? "ran" : "failed"}"
  puts out
  failed = true unless ok
  ctx["steps.#{s["id"]}.outcome"] = ok ? "success" : "failure" if s["id"]
end
puts "JOB #{failed ? "failure" : "success"}"
