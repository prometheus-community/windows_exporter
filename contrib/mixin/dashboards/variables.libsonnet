local b = import 'builders.libsonnet';
local variables = b.dashboard.spec.variables;
local query = variables.QueryVariableKind;
local datasource = variables.DatasourceVariableKind;
local common = query.withKind()
               + query.spec.withAllowCustomValue(true)
               + query.spec.withCurrent({ text: '', value: '' })
               + query.spec.withHide('dontHide')
               + query.spec.withIncludeAll(false)
               + query.spec.withMulti(false)
               + query.spec.withOptions([])
               + query.spec.withRefresh('onTimeRangeChanged')
               + query.spec.withRegex('')
               + query.spec.withSkipUrlSync(false)
               + query.spec.withSort('alphabeticalAsc');
// Query types of the Prometheus variable editor.
local labelValues = 1;
local queryResult = 3;
local new(name, definition, qryType=labelValues) = common
                                                   + query.spec.withName(name)
                                                   + query.spec.withDefinition(definition)
                                                   + query.spec.withQuery(b.dataQuery({
                                                     qryType: qryType,
                                                     query: definition,
                                                     refId: 'PrometheusVariableQueryEditor-VariableQuery',
                                                   }));

local all = query.spec.withCurrent({
              text: [
                'All',
              ],
              value: [
                '$__all',
              ],
            })
            + query.spec.withIncludeAll(true)
            + query.spec.withMulti(true);
local job = new('job', 'label_values(windows_os_hostname, job)')
            + all
            + query.spec.withLabel('Job');

// The Hyper-V cluster dashboard selects a failover cluster by its name, which
// the mscluster collector reports, and the hosts that are nodes of it.
local cluster = [
  new('cluster', 'label_values(windows_mscluster_cluster_quorum_type_value{job=~"$job"}, cluster)')
  + query.spec.withLabel('Cluster'),
  new('cluster_instance', 'label_values(windows_mscluster_cluster_quorum_type_value{job=~"$job", cluster="$cluster"}, instance)')
  + all
  + query.spec.withHide('hideVariable')
  + query.spec.withLabel('Cluster hosts'),
  new('instance', 'label_values(windows_mscluster_cluster_quorum_type_value{job=~"$job", cluster="$cluster"}, instance)')
  + query.spec.withLabel('Host'),
  // The value is the GUID of the VM, because names are not unique in a cluster.
  // The list shows the name with the first block of the GUID.
  new('vm', 'query_result(label_join(label_replace(max by (vm, vm_id) (windows_hyperv_vm_processors{job=~"$job", instance=~"$cluster_instance"}), "short_id", "($1)", "vm_id", "([^-]*).*"), "display", " ", "vm", "short_id"))', queryResult)
  + query.spec.withRegex('/display="(?<text>[^"]+)".*vm_id="(?<value>[^"]+)"/')
  + query.spec.withLabel('VM'),
];

// Variables of disabled collectors are left out. With hypervCluster, the
// variables of the Hyper-V cluster dashboard.
function(on, hypervCluster=false) [variable for variable in [
  datasource.withKind()
  + datasource.spec.withAllowCustomValue(true)
  + datasource.spec.withCurrent({
    text: '',
    value: '',
  })
  + datasource.spec.withHide('dontHide')
  + datasource.spec.withIncludeAll(false)
  + datasource.spec.withLabel('Data source')
  + datasource.spec.withMulti(false)
  + datasource.spec.withName('datasource')
  + datasource.spec.withOptions([])
  + datasource.spec.withPluginId('prometheus')
  + datasource.spec.withRefresh('onDashboardLoad')
  + datasource.spec.withRegex('')
  + datasource.spec.withSkipUrlSync(false)
  ,
  job,
] + (if hypervCluster then cluster else [
       new('hostname', 'label_values(windows_os_hostname{job=~"$job"}, hostname)')
       + query.spec.withCurrent({
         text: [
           'All',
         ],
         value: [
           '$__all',
         ],
       })
       + query.spec.withIncludeAll(true)
       + query.spec.withLabel('Hostname')
       + query.spec.withMulti(true)
       ,
       new('instance', 'label_values(windows_os_hostname{job=~"$job", hostname=~"$hostname"}, instance)')
       + query.spec.withLabel('Instance')
       ,
       if on('logical_disk') then new('volume', 'label_values(windows_logical_disk_size_bytes{job=~"$job", instance="$instance"}, volume)')
                                  + query.spec.withCurrent({
                                    text: [
                                      'All',
                                    ],
                                    value: [
                                      '$__all',
                                    ],
                                  })
                                  + query.spec.withIncludeAll(true)
                                  + query.spec.withLabel('Volume')
                                  + query.spec.withMulti(true)
                                  + query.spec.withRegex('/^(?!HarddiskVolume).+$/')
       ,
       if on('net') then new('nic', 'label_values(windows_net_bytes_total{job=~"$job", instance="$instance"}, nic)')
                         + query.spec.withCurrent({
                           text: [
                             'All',
                           ],
                           value: [
                             '$__all',
                           ],
                         })
                         + query.spec.withIncludeAll(true)
                         + query.spec.withLabel('Network interface')
                         + query.spec.withMulti(true)
                         + query.spec.withRegex('/^(?!isatap|Teredo|6to4).+$/'),
       if on('process') then new('process', 'label_values(windows_process_info{job=~"$job", instance="$instance", process_id!="0"}, process)')
                             + query.spec.withCurrent({
                               text: [
                                 'All',
                               ],
                               value: [
                                 '$__all',
                               ],
                             })
                             + query.spec.withIncludeAll(true)
                             + query.spec.withLabel('Process')
                             + query.spec.withMulti(true),
       if on('process') then variables.CustomVariableKind.withKind()
                             + variables.CustomVariableKind.withSpec({
                               name: 'process_top',
                               label: 'Top N processes',
                               description: 'Maximum number of processes per graph. Summary counters include all selected processes.',
                               query: '5,10,20',
                               current: { text: '10', value: '10' },
                               options: [{ text: value, value: value, selected: value == '10' } for value in ['5', '10', '20']],
                               multi: false,
                               includeAll: false,
                               allowCustomValue: false,
                               hide: 'dontHide',
                               skipUrlSync: false,
                             }),
       if on('mssql') then new('mssql_instance', 'label_values(windows_mssql_collector_success{job=~"$job", instance="$instance"}, mssql_instance)')
                           + query.spec.withLabel('SQL Server instance'),
       if on('mssql') then new('database', 'label_values(windows_mssql_databases_data_files_size_bytes{job=~"$job", instance="$instance", mssql_instance="$mssql_instance"}, database)')
                           + query.spec.withCurrent({
                             text: [
                               'All',
                             ],
                             value: [
                               '$__all',
                             ],
                           })
                           + query.spec.withIncludeAll(true)
                           + query.spec.withLabel('Database')
                           + query.spec.withMulti(true),
     ]) if variable != null]
