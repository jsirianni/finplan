describe systemd_service('finplan') do
  it { should be_installed }
  it { should be_running }
  it { should_not be_enabled }
end

# Use the manager's effective properties, including overrides.
{
  'User' => 'finplan',
  'Group' => 'finplan',
  'WorkingDirectory' => '/var/lib/finplan',
  'UMask' => '0077',
  'Restart' => 'on-failure',
  'RestartUSec' => '5s',
  'CapabilityBoundingSet' => '',
  'AmbientCapabilities' => '',
  'ProtectSystem' => 'strict',
  'ProtectHome' => 'yes',
  'StateDirectory' => 'finplan',
  'StateDirectoryMode' => '0700',
  'LogsDirectory' => 'finplan',
  'LogsDirectoryMode' => '0750',
  'NoNewPrivileges' => 'yes',
  'PrivateTmp' => 'yes',
  'PrivateDevices' => 'yes',
  'ProtectKernelTunables' => 'yes',
  'ProtectKernelModules' => 'yes',
  'ProtectKernelLogs' => 'yes',
  'ProtectControlGroups' => 'yes',
  'RestrictSUIDSGID' => 'yes',
  'RestrictRealtime' => 'yes',
  'RestrictNamespaces' => 'yes',
  'LockPersonality' => 'yes',
  'MemoryDenyWriteExecute' => 'yes',
}.each do |property, expected|
  describe command("systemctl show --all --property=#{property} finplan.service") do
    its('exit_status') { should eq 0 }
    its('stdout') { should eq "#{property}=#{expected}\n" }
  end
end

describe command('systemctl show -P RestrictAddressFamilies finplan.service') do
  its('stdout') { should match /\A(?=.*\bAF_UNIX\b)(?=.*\bAF_INET\b)(?=.*\bAF_INET6\b)AF_\w+ AF_\w+ AF_\w+\n\z/ }
end

describe processes(%r{^/usr/bin/finplan --config /etc/finplan/config\.yaml$}) do
  its('users') { should eq ['finplan'] }
end

pid = command('systemctl show -P MainPID finplan.service').stdout.strip
raise 'Expected a running service' unless pid.match?(/\A[1-9]\d*\z/)
describe command("ps -o group= -p #{pid}") do
  its('stdout') { should match /\A\s*finplan\s*\z/ }
end
describe command("readlink /proc/#{pid}/cwd") do
  its('stdout') { should eq "/var/lib/finplan\n" }
end
describe file("/proc/#{pid}/status") do
  its('content') { should match /^Umask:\s+0077$/ }
  its('content') { should match /^NoNewPrivs:\s+1$/ }
  %w[CapEff CapBnd CapAmb].each do |name|
    its('content') { should match /^#{name}:\s+0+$/ }
  end
end
