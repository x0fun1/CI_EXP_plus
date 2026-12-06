function New-BeijingBuildStamp {
    param([DateTimeOffset] $Now = [DateTimeOffset]::Now)

    $beijingTime = [TimeZoneInfo]::ConvertTimeBySystemTimeZoneId($Now, 'China Standard Time')
    $timestamp = $beijingTime.ToString('yyyyMMdd-HHmmss', [Globalization.CultureInfo]::InvariantCulture)
    return "$timestamp-local"
}
