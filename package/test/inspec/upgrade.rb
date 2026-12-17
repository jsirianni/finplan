describe user('finplan') do
  its('uid') { should eq ::File.read('/tmp/old-uid').to_i }
  its('gid') { should eq ::File.read('/tmp/old-gid').to_i }
  its('group') { should eq 'finplan' }
end

describe systemd_service('finplan') do
  it { should be_installed }
  if ::File.read('/artifacts/state').strip == 'active'
    it { should be_enabled }
    it { should be_running }
  else
    it { should_not be_enabled }
    it { should_not be_running }
  end
end

describe command('systemctl show -P Description finplan.service') do
  its('stdout') { should eq "Finplan upgrade fixture\n" }
end
describe command('systemctl show -P NeedDaemonReload finplan.service') do
  its('stdout') { should eq "no\n" }
end

describe command('sha256sum -c /tmp/before') do
  its('exit_status') { should eq 0 }
end

[
  ['/etc/finplan',                      'root',    '0750'],
  ['/etc/finplan/config.yaml',          'root',    '0640'],
  ['/var/lib/finplan',                  'finplan', '0700'],
  ['/var/lib/finplan/data',             'finplan', '0700'],
  ['/var/lib/finplan/data/finplan.db',  'finplan', '0600'],
  ['/var/log/finplan',                  'finplan', '0750'],
  ['/var/log/finplan/finplan.log',      'finplan', '0600'],
].each do |path, owner, mode_bits|
  describe file(path) do
    its('owner') { should eq owner }
    its('group') { should eq 'finplan' }
    its('mode') { should cmp mode_bits }
  end
end
