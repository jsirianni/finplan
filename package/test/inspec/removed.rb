describe package('finplan') do
  it { should_not be_installed }
end

%w[/usr/bin/finplan /usr/share/doc/finplan/CONFIGURATION.md /usr/lib/systemd/system/finplan.service].each do |path|
  describe file(path) do
    it { should_not exist }
  end
end

describe user('finplan') do
  it { should exist }
end
describe group('finplan') do
  it { should exist }
end

{
  '/var/lib/finplan/data/finplan.db' => "saved data\n",
  '/var/log/finplan/finplan.log' => "saved log\n",
}.each do |path, expected|
  describe file(path) do
    its('owner') { should eq 'finplan' }
    its('group') { should eq 'finplan' }
    its('mode') { should cmp '0600' }
    its('content') { should eq expected }
  end
end
