describe package('finplan') do
  it { should be_installed }
end

describe user('finplan') do
  it { should exist }
  its('uid') { should be > 0 }
  its('gid') { should be > 0 }
  its('group') { should eq 'finplan' }
  its('home') { should eq '/var/lib/finplan' }
  its('shell') { should match %r{^/(usr/)?sbin/nologin$} }
end

describe command("getent shadow finplan | grep -q '^finplan:[!*]'") do
  its('exit_status') { should eq 0 }
end

# Both the primary GID and supplementary membership must be exclusive.
describe command(%q(getent group | awk -F: -v g="$(id -g finplan)" '$3 == g {print $1 ":" $4}')) do
  its('stdout') { should match /\Afinplan:(finplan)?\n\z/ }
end
describe command(%q(getent passwd | awk -F: -v g="$(id -g finplan)" '$4 == g {print $1}')) do
  its('stdout') { should eq "finplan\n" }
end

[
  ['/usr/bin/finplan',                         'file',      'root',    'root',    '0755'],
  ['/usr/lib/systemd/system/finplan.service',  'file',      'root',    'root',    '0644'],
  ['/usr/share/doc/finplan/CONFIGURATION.md',  'file',      'root',    'root',    '0644'],
  ['/etc/finplan',                             'directory', 'root',    'finplan', '0750'],
  ['/etc/finplan/config.yaml',                 'file',      'root',    'finplan', '0640'],
  ['/var/lib/finplan',                         'directory', 'finplan', 'finplan', '0700'],
  ['/var/lib/finplan/data',                    'directory', 'finplan', 'finplan', '0700'],
  ['/var/log/finplan',                         'directory', 'finplan', 'finplan', '0750'],
].each do |path, kind, owner, group_name, mode_bits|
  describe file(path) do
    it { should_not be_symlink }
    its('type') { should eq kind }
    its('owner') { should eq owner }
    its('group') { should eq group_name }
    its('mode') { should cmp mode_bits }
  end
end

describe yaml('/etc/finplan/config.yaml') do
  its(['server', 'bind']) { should eq '127.0.0.1' }
  its(['server', 'port']) { should eq 8080 }
  its(['database', 'driver']) { should eq 'sqlite' }
  its(['database', 'path']) { should eq '/var/lib/finplan/data/finplan.db' }
  its(['logging', 'output']) { should eq 'file' }
  its(['logging', 'file', 'path']) { should eq '/var/log/finplan/finplan.log' }
  its(['logging', 'file', 'rotation', 'max_size_mb']) { should eq 100 }
  its(['logging', 'file', 'rotation', 'max_backups']) { should eq 7 }
  its(['logging', 'file', 'rotation', 'max_age_days']) { should eq 30 }
  its(['logging', 'file', 'rotation', 'compress']) { should eq true }
end

%w[/var/lib/finplan/data /var/log/finplan].each do |path|
  describe command("ls -A #{path}") do
    its('exit_status') { should eq 0 }
    its('stdout') { should be_empty }
  end
end
