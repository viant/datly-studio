(${binding}.owner_id = $Subject OR EXISTS (
      SELECT 1 FROM components studio_sdk_report
      JOIN component_acl studio_sdk_acl ON studio_sdk_acl.report_id = studio_sdk_report.id
      WHERE (studio_sdk_report.default_connector_name = ${binding}.name OR ($ForView=TRUE AND ${binding}.scope_id<>'' AND studio_sdk_report.default_connector_name=CONCAT('scoped:',${binding}.scope_id,':',${binding}.name)))
        AND studio_sdk_report.deleted_at IS NULL
        AND studio_sdk_acl.subject_type = 'user'
        AND studio_sdk_acl.subject_id = $Subject
        AND ((${binding}.scope_id='' AND studio_sdk_acl.can_view=TRUE AND ($ReaderNamespace='' OR NOT EXISTS (
               SELECT 1 FROM connectors o WHERE studio_sdk_report.namespace_id<>'' AND o.name=CONCAT('scoped:',studio_sdk_report.namespace_id,':',${binding}.name) AND o.deleted_at IS NULL))) OR
             (${binding}.scope_id=studio_sdk_report.namespace_id AND ${binding}.scope_id<>'' AND (($ForView=TRUE AND studio_sdk_acl.can_view=TRUE) OR ($ForView=FALSE AND studio_sdk_acl.can_edit=TRUE))))
  ))
