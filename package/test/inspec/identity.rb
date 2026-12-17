# A failed reinstall must leave the originally accepted identity and package.
describe package('finplan') do
  it { should be_installed }
end
describe user('finplan') do
  its('uid') { should eq 851 }
  its('gid') { should eq 852 }
  its('group') { should eq 'finplan' }
end
describe file('/etc/finplan/config.yaml') do
  its('owner') { should eq 'root' }
  its('group') { should eq 'finplan' }
  its('mode') { should cmp '0640' }
  its('content') { should match /# operator edit/ }
end
